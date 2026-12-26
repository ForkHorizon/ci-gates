// The language commands that depend on what is on the disk, and the gofmt step, which is a shell line here.
package checkspec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

func languageCommands(t *testing.T, id string, run Target) []Command {
	t.Helper()
	commands, err := Commands(t.Context(), Spec{ID: id}, run)
	if err != nil {
		t.Fatal(err)
	}
	return commands
}

// modules are the folders golangci-lint runs in.
func modules(t *testing.T, run Target) []string {
	t.Helper()
	var folders []string
	for _, one := range languageCommands(t, "go-quality", run) {
		if one.Argv[len(one.Argv)-3] == "golangci-lint" {
			folders = append(folders, one.Argv[3])
		}
	}
	return folders
}

func TestGoModulesComeFromTheRunsList(t *testing.T) {
	t.Parallel()
	root, names := t.TempDir(), filepath.Join(t.TempDir(), "git-files") // not a git repository: git would fail
	for _, name := range []string{"app/go.mod", "tool/go.mod", "Build/go.mod", "upper/GO.MOD", "bin/go.mod", "vendored/go.mod", "folder/go.mod/x"} {
		write(t, filepath.Join(root, name), "module m\n")
	}
	if err := os.MkdirAll(filepath.Join(root, "linked"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "app/go.mod"), filepath.Join(root, "linked/go.mod")); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(root, "build"))
	ignoresCase := err == nil
	run := target(root)
	run.Listing = names
	for _, test := range []struct {
		listed, want []string
		ignoresCase  bool // needs such a disk
	}{
		{listed: []string{"tool/go.mod", "app/go.mod", "app/go.mod.bak", "gone/go.mod"}, want: []string{"app", "tool"}},
		{listed: []string{"linked/go.mod", "folder/go.mod"}, want: []string{"linked"}},
		{listed: []string{"upper/GO.MOD"}, want: []string{"upper"}},
		{listed: []string{"vendored/go.mod", "bin/go.mod"}, want: []string{"bin", "vendored"}},
		{listed: []string{"Build/go.mod"}, want: []string{"Build"}},
		{listed: []string{"app/go.mod", "build/go.mod"}, want: []string{"app", "Build"}, ignoresCase: true},
		{listed: []string{"APP/go.mod", "app/GO.MOD", "app/go.mod", "upper/go.mod"}, want: []string{"app", "upper"}, ignoresCase: true},
		{listed: []string{"README.md"}},
	} {
		if test.ignoresCase && !ignoresCase {
			continue
		}
		write(t, names, strings.Join(test.listed, "\x00")+"\x00")
		if got := modules(t, run); !slices.Equal(got, test.want) {
			t.Errorf("%q: got %q, want %q", test.listed, got, test.want)
		}
	}
	for _, broken := range []string{"", "app/go.mod", "app/go.mod\x00too"} {
		write(t, names, broken)
		if commands, err := Commands(t.Context(), Spec{ID: "go-quality"}, run); err == nil || !strings.HasSuffix(err.Error(), "is empty or cut short") {
			t.Errorf("list %q: got %v and error %v", broken, commands, err)
		}
	}
}

// TestGoModulesWithoutGitAreAnError: "no go.mod" would only skip the check.
func TestGoModulesWithoutGitAreAnError(t *testing.T) {
	t.Parallel()
	root := repository(t, map[string]string{"go.mod": "module m\n", ".git/index": "not an index"})
	commands, err := Commands(t.Context(), Spec{ID: "go-quality"}, target(root))
	if err == nil || !strings.HasPrefix(err.Error(), "cannot list the files of the repository: ") || commands != nil {
		t.Errorf("got %v and error %v", commands, err)
	}
}

func TestGofmtStep(t *testing.T) {
	t.Parallel()
	const formatted, unformatted = "package a\n", "package a\n\nvar  X = 1\n"
	for name, test := range map[string]struct {
		files  map[string]string
		code   int
		output string
	}{
		"formatted":   {map[string]string{"it's a/a.go": formatted}, 0, ""},
		"unformatted": {map[string]string{"it's a/a.go": unformatted, "it's a/b.go": formatted, "it's a/sub/c.go": unformatted}, 1, "a.go\nsub/c.go\n"},
		"no go code":  {map[string]string{"it's a/a.go": "package a\nfunc {\n", "it's a/b.go": unformatted}, 1, "a.go:2:6: expected 'IDENT', found '{'\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test.files["it's a/go.mod"] = "module m\n"
			run := target(repository(t, test.files))
			outcome := command.Run(t.Context(), command.Spec{Argv: gofmtStep(t, run), Dir: run.Root})
			if outcome.Code != test.code || outcome.Output != test.output {
				t.Errorf("code %d, output %q; want %d, %q", outcome.Code, outcome.Output, test.code, test.output)
			}
		})
	}
	t.Run("folder that is gone", func(t *testing.T) {
		t.Parallel()
		argv := gofmtStep(t, target(repository(t, map[string]string{"a/go.mod": "module m\n"})))
		if outcome := command.Run(t.Context(), command.Spec{Argv: argv, Dir: t.TempDir()}); outcome.Code == 0 {
			t.Errorf("passed: %s", outcome.Output)
		}
	})
}

func gofmtStep(t *testing.T, run Target) []string {
	t.Helper()
	for _, one := range languageCommands(t, "go-quality", run) {
		if slices.Contains(one.Argv, "gofmt") {
			return one.Argv
		}
	}
	t.Fatal("no gofmt step")
	return nil
}

func TestFilesThatAreNotUTF8(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, filepath.Join(root, "yarn.lock"), "")
	write(t, filepath.Join(root, "package.json"), `{"dependencies": {"eslint": "`+"\xff"+`"}}`)
	if commands := languageCommands(t, "web-quality", target(root)); len(commands) != 2 {
		t.Errorf("web: %v", commands)
	}
	write(t, filepath.Join(root, "pyproject.toml"), "[tool.ruff]\n# \xff\n")
	commands, err := Commands(t.Context(), Spec{ID: "python-quality"}, target(root))
	if err == nil || !strings.HasSuffix(err.Error(), "pyproject.toml is not UTF-8") {
		t.Errorf("python: got %v and error %v", commands, err)
	}
	write(t, filepath.Join(root, "ruff.toml"), "") // pyproject.toml is then not read
	languageCommands(t, "python-quality", target(root))
}

// TestOnlyARealFileIsARuffConfig: a committed link to /dev/null must not turn the strict config off.
func TestOnlyARealFileIsARuffConfig(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.Symlink(os.DevNull, filepath.Join(root, "ruff.toml")); err != nil {
		t.Fatal(err)
	}
	for _, one := range languageCommands(t, "python-quality", target(root)) {
		if !slices.Contains(one.Argv, "/the/gates/configs/ruff-strict.toml") {
			t.Errorf("not strict: %q", one.Argv)
		}
	}
}

// TestPackageJSONThatOnlyGoRefuses: npm installs it, so the tools it declares must not be left out.
func TestPackageJSONThatOnlyGoRefuses(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, filepath.Join(root, "yarn.lock"), "")
	deep := strings.Repeat("[", 10_001) + strings.Repeat("]", 10_001)
	write(t, filepath.Join(root, "package.json"), `{"devDependencies": {"eslint": "9"}, "x": `+deep+`}`)
	commands, err := Commands(t.Context(), Spec{ID: "web-quality"}, target(root))
	if err == nil || !strings.HasPrefix(err.Error(), "package.json is nested too deep") || commands != nil {
		t.Errorf("got %v and error %v", commands, err)
	}
}

func TestSkippedKnowsOnlyItsOwnCommand(t *testing.T) {
	t.Parallel()
	skip := Command{Argv: skipped("nothing to do")[0]}
	for _, commands := range [][]Command{
		nil, {{}}, {{Argv: []string{skipFlag}}}, {skip, skip}, {{Argv: []string{"tool", skipFlag, "x", "y"}}},
	} {
		if got, ok := Skipped("id", commands); ok {
			t.Errorf("%v is skipped: %+v", commands, got)
		}
	}
	if outcome := command.Run(t.Context(), command.Spec{Argv: skip.Argv, Dir: t.TempDir()}); outcome.Code != 0 || outcome.Output != "nothing to do\n" {
		t.Errorf("code %d, output %q", outcome.Code, outcome.Output)
	}
}
