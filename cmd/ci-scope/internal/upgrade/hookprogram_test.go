// Which program the hook script starts, and with what.
package upgrade

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheHookStartsTheGoCheck(t *testing.T) {
	const refs = "refs/heads/a 1 refs/heads/a 0\n"
	for name, test := range map[string]struct {
		cli    string // CI_SCOPE_CLI, a file in the home folder
		change func(w world)
		ran    string
		code   int
	}{
		"go":                     {ran: "go # one: check --hook --tier push\n"},
		"without ci-scope-check": {change: func(w world) { w.remove("hooks/ci-scope-check") }, ran: "go # one: check --hook --tier push\n"},
		"without ci-scope":       {change: func(w world) { w.remove("hooks/ci-scope") }},
		"refused":                {change: func(w world) { w.write("out/binary", "#!/bin/sh\nexit 7\n"); w.copyBinary() }, code: 7},
		"CI_SCOPE_CLI":           {cli: "cli", ran: "cli --hook --tier push\n"},
		"CI_SCOPE_CLI refuses":   {cli: "no", code: 3},
		"CI_SCOPE_CLI missing":   {cli: "missing"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.oldInstall()
			w.must()
			w.write("cli", "#!/bin/sh\ncat\necho cli \"$@\" >>\"$OUT/ran\"\n")
			w.write("no", "#!/bin/sh\nexit 3\n")
			w.write("repo/.git/hooks/pre-push", "#!/bin/sh\necho \"$@\" >\"$OUT/args\"\ncat >\"$OUT/refs\"\n")
			if test.change != nil {
				test.change(w)
			}
			t.Setenv("CI_SCOPE_CLI", "")
			if test.cli != "" {
				t.Setenv("CI_SCOPE_CLI", filepath.Join(w.home, test.cli))
			}
			command := exec.Command(filepath.Join(w.hooks, "pre-push"), "origin", "a url")
			command.Dir, command.Stdin = filepath.Join(w.home, "repo"), strings.NewReader(refs)
			output, _ := command.CombinedOutput()
			if code := command.ProcessState.ExitCode(); code != test.code || w.read("out/ran") != test.ran {
				t.Errorf("exit %d, want %d; the check: %q, want %q\n%s", code, test.code, w.read("out/ran"), test.ran, output)
			}
			project := refs
			if test.code != 0 {
				project = ""
			}
			if got := w.read("out/refs"); got != project {
				t.Errorf("the project's hook read %q, want %q", got, project)
			}
			if got := w.read("out/args"); project != "" && got != "origin a url\n" {
				t.Errorf("the project's hook got %q", got)
			}
		})
	}
}

// copyBinary makes the installed ci-scope a plain copy of the stub.
func (w world) copyBinary() {
	w.t.Helper()
	w.remove("hooks/ci-scope")
	w.write("hooks/ci-scope", w.read("out/binary"))
}

func TestACommitRunsGoAndNoPython(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.write("path/python3", "#!/bin/sh\necho python3 \"$@\" >>\"$OUT/ran\"\n")
	repo := filepath.Join(w.home, "repo")
	w.git(repo, "commit", "-q", "--allow-empty", "-m", "before")
	w.must()
	w.git(repo, "commit", "-q", "--allow-empty", "-m", "upgraded")
	w.must("--rollback")
	w.git(repo, "commit", "-q", "--allow-empty", "-m", "rolled back")
	want := "python: --hook --tier commit\ngo # one: check --hook --tier commit\npython: --hook --tier commit\n"
	if got := w.read("out/ran"); got != want {
		t.Errorf("ran %q, want %q", got, want)
	}
}

func TestTheWrapperPassesItsArguments(t *testing.T) {
	w := newWorld(t)
	w.write("out/binary", binaryStub+"printf '<%s>' \"$@\" >\"$OUT/args\"\n")
	folder := filepath.Join(w.home, "the owner's hooks")
	w.git(w.home, "config", "--global", "core.hooksPath", folder)
	w.must()
	args := []string{"--root", "a b", `it's "quoted" $HOME`, "", "*"}
	if output, err := exec.Command(filepath.Join(folder, "ci-scope-check"), args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if got, want := w.read("out/args"), "<check><"+strings.Join(args, "><")+">"; got != want {
		t.Errorf("arguments %s, want %s", got, want)
	}
}
