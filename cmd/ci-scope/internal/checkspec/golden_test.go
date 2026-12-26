// Compares specs, config files and commands with those of the Python run path for a table of server configs.
package checkspec

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const (
	base = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	head = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// goldenRow is one row of testdata/golden.json, which a throwaway script wrote with the Python code of main.
type goldenRow struct {
	Name     string
	Config   map[string]any
	Files    map[string]string // of the repository
	Error    string
	Written  map[string]string // the config files
	Specs    []goldenSpec
	Commit   []string // the ids of the commit tier; the push tier has them all
	Commands map[string][]struct {
		Argv    [][]string
		Skipped string
	} // by event; "local" has the run's file list, "pull_request" lets the gates ask git
}

type goldenSpec struct {
	ID, Config, Speed string
	Steps             []Step
}

func goldenRows(t *testing.T) []goldenRow {
	t.Helper()
	data, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber() // as package server
	var rows []goldenRow
	if err := decoder.Decode(&rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) < 65 {
		t.Fatalf("only %d rows", len(rows))
	}
	return rows
}

// The step that is no longer Python, in the golden data and here.
var (
	pythonGofmt = []string{"python3", "-c", "import subprocess,sys; files=subprocess.check_output(['gofmt','-l','.'], text=True); print(files, end=''); sys.exit(bool(files))"}
	goGofmt     = []string{"gofmt", "-l", "."}
)

func TestEqualsPython(t *testing.T) {
	t.Parallel()
	for _, row := range goldenRows(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			root, configDir := repository(t, row.Files), filepath.Join(t.TempDir(), "cfg")
			specs, err := Build(row.Config, configDir)
			if row.Error != "" {
				if err == nil || err.Error() != row.Error || specs != nil {
					t.Fatalf("got %v and error %v, want error %s", specs, err, row.Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if written := contents(t, configDir); !reflect.DeepEqual(written, row.Written) {
				t.Errorf("config files\n got %q\nwant %q", written, row.Written)
			}
			compareSpecs(t, row, specs, configDir)
			run := Target{Root: root, Gates: "/the/gates", Base: base, Head: head}
			marks := strings.NewReplacer("<root>", root, "<gates>", run.Gates, "<config>", configDir, "<go>", goProgram(goFolders(os.LookupEnv("PATH"))))
			for event := range row.Commands {
				run.Event, run.Listing = event, ""
				if len(row.Files) > 0 && event != "pull_request" {
					run.Listing = listing(t, root)
				}
				compareCommands(t, row, specs, run, strings.NewReplacer("<listing>", run.Listing), marks)
			}
		})
	}
}

func compareSpecs(t *testing.T, row goldenRow, specs []Spec, configDir string) {
	t.Helper()
	var commit []string
	got := []goldenSpec{}
	for _, spec := range specs {
		speed := "full"
		if !spec.Full {
			speed = "fast"
			commit = append(commit, spec.ID)
		}
		config := strings.Replace(spec.Config, configDir, "<config>", 1)
		got = append(got, goldenSpec{spec.ID, config, speed, append([]Step{}, spec.Steps...)})
	}
	if !reflect.DeepEqual(got, row.Specs) {
		t.Errorf("specs\n got %+v\nwant %+v", got, row.Specs)
	}
	if !slices.Equal(commit, row.Commit) {
		t.Errorf("commit tier %v, want %v", commit, row.Commit)
	}
}

func compareCommands(t *testing.T, row goldenRow, specs []Spec, run Target, marks ...*strings.Replacer) {
	t.Helper()
	for i, spec := range specs {
		commands, err := Commands(t.Context(), spec, run)
		if err != nil {
			t.Fatal(err)
		}
		golden := row.Commands[run.Event][i]
		var got, want [][]string
		for _, command := range commands {
			got = append(got, command.Argv)
		}
		for _, argv := range golden.Argv {
			for i := range argv {
				for _, mark := range marks {
					argv[i] = mark.Replace(argv[i])
				}
			}
			if len(argv) > 4 && slices.Equal(argv[4:], pythonGofmt) {
				argv = append([]string{"sh", "-c", inFolderSilent, argv[3]}, goGofmt...)
			}
			want = append(want, argv)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s of %s\n got %q\nwant %q", run.Event, spec.ID, got, want)
		}
		skip, isSkipped := Skipped(spec.ID, commands)
		if isSkipped != (golden.Skipped != "") {
			t.Errorf("%s of %s is skipped: %v, want %q", run.Event, spec.ID, isSkipped, golden.Skipped)
		}
		if want := (result.Result{ID: spec.ID, Status: "skipped", Detail: golden.Skipped}); isSkipped && skip != want {
			t.Errorf("skipped result %+v, want %+v", skip, want)
		}
	}
}

// TestHeavyIsBuildsAndTests has every command of the golden data by its label.
func TestHeavyIsBuildsAndTests(t *testing.T) {
	t.Parallel()
	found := map[bool]map[string]bool{true: {}, false: {}}
	for _, row := range goldenRows(t) {
		specs, err := Build(row.Config, t.TempDir())
		if err != nil {
			continue
		}
		root := repository(t, row.Files)
		for _, spec := range specs {
			commands, err := Commands(t.Context(), spec, target(root))
			if err != nil {
				t.Fatal(err)
			}
			for _, one := range commands {
				label := command.Label(one.Argv)
				if spec.ID == "project-tests" {
					label = "a test step"
				}
				label, _, _ = strings.Cut(label, " (") // the module
				found[one.Heavy][label] = true
			}
		}
	}
	want := map[bool][]string{
		true: {
			"a test step", "cargo clippy", "npm ci", "pnpm install", "swift-compile-gate", "swift-quality-gate build",
			"swift-quality-gate dead-code", "tsc", "yarn install",
		},
		false: {
			"agent_docs_stable", "cargo deny", "cargo fmt", "code-linter", "duplicate_blocks", "env", "eslint", "file_roles",
			"forbidden_constructs", "go mod", "go vet", "gofmt", "golangci-lint run", "jscpd", "knip", "python", "ruff check",
			"ruff format", "swift-quality-gate format",
		},
	}
	for heavy, labels := range want {
		var got []string
		for label := range found[heavy] {
			got = append(got, label)
		}
		if slices.Sort(got); !slices.Equal(got, labels) {
			t.Errorf("heavy %v\n got %q\nwant %q", heavy, got, labels)
		}
	}
}

func contents(t *testing.T, folder string) map[string]string {
	t.Helper()
	entries, _ := os.ReadDir(folder)
	var found map[string]string
	for _, entry := range entries {
		text, err := os.ReadFile(filepath.Join(folder, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if found == nil {
			found = map[string]string{}
		}
		found[entry.Name()] = string(text)
	}
	return found
}

func TestMain(m *testing.M) {
	for _, entry := range os.Environ() { // a hook's GIT_* variables must not reach the temporary repositories
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	_ = os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	_ = os.Setenv("XDG_CONFIG_HOME", os.DevNull) // the developer's own git/ignore
	_ = os.Unsetenv("CDPATH")                    // with it cd prints the folder
	os.Exit(m.Run())
}

// repository is a new git repository with these files, none of them added.
func repository(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	if output, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	for name, text := range files {
		write(t, filepath.Join(root, name), text)
	}
	return root
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// listing is the run's file list as the run writes it.
func listing(t *testing.T, root string) string {
	t.Helper()
	listed, err := exec.Command("git", "-C", root, "ls-files", "-co", "--exclude-standard", "-z").Output()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "git-files")
	write(t, path, string(listed))
	return path
}
