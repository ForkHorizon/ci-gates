// What the golden table cannot hold: values of a wrong type, a failed write, and the gates reading what is written.
package checkspec

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

// changed is a config with every lane on, after an edit.
func changed(t *testing.T, edit func(lanes map[string]map[string]any)) map[string]any {
	t.Helper()
	params := map[string]any{"forbidSuppressions": true, "ignore": []any{}}
	for name, limit := range map[string]json.Number{"maxFileLines": "600", "maxFunctionLines": "80", "maxNestingDepth": "4", "maxParameters": "5"} {
		params[name] = limit
	}
	lanes := map[string]map[string]any{
		"code-rules":  {"enabled": true, "params": params},
		"agent-guard": {"enabled": true},
		"language":    {"enabled": true, "adapters": []any{"rust"}},
		"tests":       {"enabled": true, "command": "make test"},
	}
	edit(lanes)
	plain := map[string]any{}
	for name, lane := range lanes {
		plain[name] = lane
	}
	return map[string]any{"schema": json.Number("1"), "lanes": plain}
}

// TestWrongTypesAreErrors: a lane whose switch cannot be read must not count as a lane that is off.
func TestWrongTypesAreErrors(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(lanes map[string]map[string]any){
		"enabled":            func(lanes map[string]map[string]any) { lanes["agent-guard"]["enabled"] = nil },
		"params":             func(lanes map[string]map[string]any) { lanes["code-rules"]["params"] = "x" },
		"adapters":           func(lanes map[string]map[string]any) { lanes["language"]["adapters"] = []any{json.Number("1")} },
		"command":            func(lanes map[string]map[string]any) { lanes["tests"]["command"] = nil },
		"maxFileLines":       func(lanes map[string]map[string]any) { rules(lanes)["maxFileLines"] = "600" },
		"ignore":             func(lanes map[string]map[string]any) { rules(lanes)["ignore"] = "abc" },
		"forbidSuppressions": func(lanes map[string]map[string]any) { rules(lanes)["forbidSuppressions"] = json.Number("0") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			specs, err := Build(changed(t, edit), t.TempDir())
			if want := "the project config has a wrong value for " + name; err == nil || err.Error() != want || specs != nil {
				t.Errorf("got %v and error %v, want error %s", specs, err, want)
			}
		})
	}
	if _, err := Build(changed(t, func(map[string]map[string]any) {}), t.TempDir()); err != nil {
		t.Errorf("the config without an edit: %v", err)
	}
}

func rules(lanes map[string]map[string]any) map[string]any {
	return lanes["code-rules"]["params"].(map[string]any)
}

func TestConfigThatCannotBeWrittenIsAnError(t *testing.T) {
	t.Parallel()
	noFolder := filepath.Join(t.TempDir(), "file")
	write(t, noFolder, "")
	folders := []string{noFolder, "", "relative"}
	for _, name := range []string{"code-linter.json", "duplicate-blocks.json"} { // a folder is where the file goes
		folder := t.TempDir()
		if err := os.Mkdir(filepath.Join(folder, name), 0o700); err != nil {
			t.Fatal(err)
		}
		folders = append(folders, folder)
	}
	for _, folder := range folders {
		if specs, err := Build(changed(t, func(map[string]map[string]any) {}), folder); err == nil || specs != nil {
			t.Errorf("%q: got %v and error %v", folder, specs, err)
		}
	}
}

// target is a complete one for a local run.
func target(root string) Target {
	return Target{Root: root, Gates: "/the/gates", Base: base, Head: head, Event: "local"}
}

// TestTargetThatWeakensAGateIsAnError: with an empty base the gates compare a commit with itself and pass, and a relative
// path is one of the project's own files.
func TestTargetThatWeakensAGateIsAnError(t *testing.T) {
	t.Parallel()
	const incomplete = "file-roles needs the root, the gates, the base, the head and the event of the run"
	for name, test := range map[string]struct {
		edit func(*Target)
		want string
	}{
		"no root":          {func(run *Target) { run.Root = "" }, incomplete},
		"no gates":         {func(run *Target) { run.Gates = "" }, incomplete},
		"no base":          {func(run *Target) { run.Base = "" }, incomplete},
		"no head":          {func(run *Target) { run.Head = "" }, incomplete},
		"no event":         {func(run *Target) { run.Event = "" }, incomplete},
		"unknown event":    {func(run *Target) { run.Event = "worktree" }, `file-roles does not know the event "worktree"`},
		"relative root":    {func(run *Target) { run.Root = "x" }, `file-roles needs absolute paths: "x", "/the/gates", ""`},
		"relative gates":   {func(run *Target) { run.Gates = "." }, `file-roles needs absolute paths: "/project", ".", ""`},
		"relative listing": {func(run *Target) { run.Listing = "x" }, `file-roles needs absolute paths: "/project", "/the/gates", "x"`},
	} {
		run := target("/project")
		test.edit(&run)
		commands, err := Commands(t.Context(), Spec{ID: "file-roles"}, run)
		if commands != nil || err == nil || err.Error() != test.want {
			t.Errorf("%s: got %v and error %v", name, commands, err)
		}
	}
}

func TestCheckWithoutCommandsIsAnError(t *testing.T) {
	t.Parallel()
	if commands, err := Commands(t.Context(), Spec{ID: "project-tests"}, target("/project")); err == nil || err.Error() != "project-tests has no command to run" {
		t.Errorf("got %v and error %v", commands, err)
	}
}

// TestOnlyAConfigOutsideTheProjectIsTrusted: a relative path could be a file of the project.
func TestOnlyAConfigOutsideTheProjectIsTrusted(t *testing.T) {
	t.Parallel()
	for config, trusted := range map[string]bool{"/cfg/code-linter.json": true, "code-linter.json": false} {
		commands, err := Commands(t.Context(), Spec{ID: "code-linter", Config: config}, target("/project"))
		if err != nil || slices.Contains(commands[0].Argv, "--trusted-config") != trusted {
			t.Errorf("%s: %v, error %v", config, commands, err)
		}
	}
}

func TestUnknownCheckIsAnError(t *testing.T) {
	t.Parallel()
	if commands, err := Commands(t.Context(), Spec{ID: "unity"}, target("/project")); err == nil || err.Error() != "unsupported executor adapter: unity" {
		t.Errorf("got %v and error %v", commands, err)
	}
}

// TestGatesReadTheirConfig runs the commands of two checks as the run does.
func TestGatesReadTheirConfig(t *testing.T) {
	t.Parallel()
	gates, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	specs, err := Build(changed(t, func(lanes map[string]map[string]any) {
		rules(lanes)["maxFileLines"] = json.Number("100")
		rules(lanes)["ignore"] = []any{"generated/**"}
	}), filepath.Join(t.TempDir(), "cfg"))
	if err != nil {
		t.Fatal(err)
	}
	root := longAndCopiedFiles(t)
	for id, want := range map[string]struct {
		found  []string
		absent string
	}{
		"code-linter":      {[]string{"::error file=long.py"}, "::error file=generated"},
		"duplicate-blocks": {[]string{"one.ts", "two.ts"}, "generated/"},
	} {
		spec := specs[slices.IndexFunc(specs, func(one Spec) bool { return one.ID == id })]
		commands, err := Commands(t.Context(), spec, Target{Root: root, Gates: gates, Base: "HEAD", Head: "HEAD", Event: "push", Listing: listing(t, root)})
		if err != nil {
			t.Fatal(err)
		}
		argv := commands[0].Argv
		if id == "duplicate-blocks" { // there is no commit to compare with
			argv = replaced(argv, map[string]string{"new": "all", "committed": "worktree"})
		}
		outcome := command.Run(t.Context(), command.Spec{Argv: argv, Dir: root})
		if outcome.Code != 1 || strings.Contains(outcome.Output, want.absent) {
			t.Errorf("%s: code %d\n%s", id, outcome.Code, outcome.Output)
		}
		for _, name := range want.found {
			if !strings.Contains(outcome.Output, name) {
				t.Errorf("%s does not report %s\n%s", id, name, outcome.Output)
			}
		}
	}
}

// longAndCopiedFiles is a repository with a file of 150 lines and a block in two files, and both in generated/ too.
func longAndCopiedFiles(t *testing.T) string {
	t.Helper()
	block, long := "", strings.Repeat("x = 1\n", 150)
	for i := range 12 {
		block += "value_" + string(rune('a'+i)) + " = compute()\n"
	}
	root := repository(t, map[string]string{
		"ok.py": "x = 1\n", "long.py": long, "generated/long.py": long,
		"one.ts": block, "two.ts": block, "generated/sub/three.ts": block,
	})
	if output, err := exec.Command("git", "-C", root, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, output)
	}
	return root
}

func replaced(argv []string, words map[string]string) []string {
	var changed []string
	for _, word := range argv {
		if other, ok := words[word]; ok {
			word = other
		}
		changed = append(changed, word)
	}
	return changed
}

// TestTestsSeeTheCommitsTheyCheck: in the environment, because the text of the command names its remembered count.
func TestTestsSeeTheCommitsTheyCheck(t *testing.T) {
	t.Parallel()
	script := `test "$CI_SCOPE_BASE_SHA" = ` + base + ` && test "$CI_SCOPE_HEAD_SHA" = ` + head
	run := target(t.TempDir())
	commands, err := Commands(t.Context(), Spec{ID: "project-tests", Steps: []Step{{"a", "other", script}, {"b", "other", script}}}, run)
	if err != nil || len(commands) != 2 {
		t.Fatalf("%d commands, error %v", len(commands), err)
	}
	for _, one := range commands {
		if outcome := command.Run(t.Context(), command.Spec{Argv: one.Argv, Dir: run.Root, Extra: one.Extra}); outcome.Code != 0 {
			t.Errorf("code %d: %s", outcome.Code, outcome.Output)
		}
	}
	others, err := Commands(t.Context(), Spec{ID: "rust-quality"}, run)
	if err != nil || len(others) != 2 || others[0].Extra != nil || others[1].Extra != nil {
		t.Errorf("another check: %+v, error %v", others, err)
	}
}

func TestGoIsFoundOutsideOfPath(t *testing.T) {
	t.Parallel()
	first, second := t.TempDir(), t.TempDir()
	for _, folder := range []string{first, second} {
		write(t, filepath.Join(folder, "go"), "#!/bin/sh\n")
	}
	if err := os.Chmod(filepath.Join(second, "go"), 0o700); err != nil { // the first cannot be run
		t.Fatal(err)
	}
	if got, want := goProgram([]string{"/nowhere", first, second}), filepath.Join(second, "go"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got := goProgram([]string{first}); got != "go" {
		t.Errorf("without a go: %s", got)
	}
	further := []string{"/opt/homebrew/bin", "/usr/local/go/bin", "/usr/local/bin"}
	if got := goFolders("/a:/b", true); !slices.Equal(got, append([]string{"/a", "/b"}, further...)) {
		t.Errorf("with a PATH: %q", got)
	}
	if got := goFolders("", false); !slices.Equal(got, append([]string{"/bin", "/usr/bin"}, further...)) {
		t.Errorf("without a PATH: %q", got)
	}
}
