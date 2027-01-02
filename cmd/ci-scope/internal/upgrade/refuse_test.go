// What the upgrade refuses, and that it changes nothing then.
package upgrade

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAForeignFileIsNotOverwritten(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	for _, name := range fileNames {
		ours := w.read("hooks/" + name)
		message := filepath.Join(w.hooks, name) + " already exists and was not written by CI Scope; not overwriting it"
		w.write("hooks/"+name, "#!/bin/sh\necho mine\n")
		w.refused(message)
		w.refused(message, "--rollback")
		w.remove("hooks/" + name)
		if err := os.Symlink(filepath.Join(w.home, "not there"), filepath.Join(w.hooks, name)); err != nil {
			t.Fatal(err)
		}
		w.refused(message)
		w.remove("hooks/" + name)
		w.write("hooks/"+name, ours)
	}
	if _, err := os.Stat(w.bin); !os.IsNotExist(err) {
		t.Errorf("a refused upgrade made %s: %v", w.bin, err)
	}
	w.must() // all files are ours again
}

func TestACopyThatIsNotACommitIsRefused(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.write(".ci-scope/gates/new/file.go", "")
	w.refused("changes that are not committed")
	w.remove(".ci-scope/gates/new")
	w.write(".ci-scope/gates/version", "edited")
	w.refused("changes that are not committed")
	w.git(w.gates, "checkout", "-q", ".")
	w.git(w.home, "init", "-q", "empty")
	w.refused("has no commit checked out", "--gates", filepath.Join(w.home, "empty"))
	w.refused("cannot read the ci-gates copy", "--gates", filepath.Join(w.home, "missing"))
	if got := w.read("out/builds"); got != "" {
		t.Errorf("built: %s", got)
	}
}

func TestACopyThatMovesDuringTheBuild(t *testing.T) {
	for _, what := range []string{"move", "edit"} {
		t.Run(what, func(t *testing.T) {
			w := newWorld(t)
			w.oldInstall()
			sha := w.git(w.gates, "rev-parse", "HEAD")
			w.write("out/"+what, "")
			w.refused("changed during the upgrade; run it again")
			if w.exists(".ci-scope/bin/" + sha) {
				t.Error("the binary of other code has the name of this commit")
			}
			w.remove("out/" + what)
			w.git(w.gates, "checkout", "-q", "-f", sha)
			w.must()
			if got := w.read("hooks/ci-scope"); got != binaryStub+"# one\n" {
				t.Errorf("installed %q", got)
			}
		})
	}
}

func TestACopyThatMovesAfterTheBuild(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.write("out/binary", "#!/bin/sh\nif [ -e \"$OUT/late\" ]; then git -C \"$HOME/.ci-scope/gates\" -c core.hooksPath=/dev/null commit -q --allow-empty -m late; fi\n"+binaryStub)
	w.must()
	w.must("--rollback")
	w.write("out/late", "") // the binary is there, so nothing is built: the copy moves while it is asked what it is
	w.refused("changed during the upgrade; run it again")
}

func TestAForeignHookWrittenDuringTheBuildIsKept(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.write("out/foreign", "")
	code, output := w.run()
	if code != 2 || !strings.Contains(output, "hooks/pre-commit already exists and was not written by CI Scope") || w.read("hooks/pre-commit") != "echo mine\n" {
		t.Errorf("exit %d, %s; the hook: %q", code, output, w.read("hooks/pre-commit"))
	}
}

func TestABuildThatGivesNoWorkingBinaryIsRefused(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.write("out/fail", "")
	w.refused("could not build the Go ci-scope CLI; install Go and retry: exit status 1\nno such package")
	w.remove("out/fail")
	w.write("out/binary", "#!/bin/sh\necho something else\n")
	w.refused("does not print the marker")
	w.write("out/binary", oldBinary+"#")
	w.refused("does not work")
	w.write("out/binary", "#!/bin/sh\n[ \"$1\" != check ] || exit 2\necho ci-scope-managed-hook\n")
	w.refused("has no check command")
	entries, err := os.ReadDir(w.bin)
	if err != nil || len(entries) != 1 || entries[0].Name() != ".lock" {
		t.Errorf("left %v, %v", entries, err)
	}
}

func TestTheHooksFolderHasToBeKnown(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.git(w.home, "config", "--global", "core.hooksPath", "~/hooks")
	w.must()
	w.git(w.home, "config", "--global", "core.hooksPath", "hooks")
	w.refused("another folder in every repository")
	w.git(w.home, "config", "--global", "--unset", "core.hooksPath")
	w.refused("core.hooksPath is not set: run python3 " + w.gates + "/scripts/install_hooks.py first")
	w.refused("core.hooksPath is not set", "--rollback")
}

func TestARollbackThatWouldLeaveNoCheckIsRefused(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.refused("nothing to roll back to", "--rollback")
	w.must()
	for _, change := range []func(){
		func() { w.remove(".ci-scope/bin/rollback/ci-scope-check") },
		func() {
			w.write(".ci-scope/bin/rollback/ci-scope-check", pythonWrapper)
			w.remove(".ci-scope/bin/rollback/pre-push")
		},
	} {
		change()
		w.refused("would run no check", "--rollback")
	}
}

func TestOneUpgradeAtATime(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	lock, err := w.store().lock()
	if err != nil {
		t.Fatal(err)
	}
	w.refused("another ci-scope upgrade is running")
	w.refused("another ci-scope upgrade is running", "--rollback")
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	w.must()
}

func TestFlags(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.refused("--gates does not go with --rollback", "--rollback", "--gates", w.gates)
	w.refused(`unexpected argument "now"`, "now")
	w.refused("flag provided but not defined: -force", "--force")
	if got := w.must("--help"); !strings.HasPrefix(got, "usage: ci-scope upgrade [--gates DIR]\n") {
		t.Errorf("help: %s", got)
	}
}
