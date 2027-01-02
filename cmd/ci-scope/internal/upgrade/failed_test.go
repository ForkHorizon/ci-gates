// A switch that fails: the set for a rollback is the one from before, and none is lost.
package upgrade

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAFailedUpgradeKeepsTheRollbackSet(t *testing.T) {
	for name, test := range map[string]struct {
		breaks, repairs func(w world)
		placed          bool // some files
	}{
		"nothing placed": {
			func(w world) { w.chmod(0o555) }, func(w world) { w.chmod(0o755) }, false,
		},
		"two files placed": {
			func(w world) { w.write("hooks/.pre-commit.upgrade/file", "") }, func(w world) { w.remove("hooks/.pre-commit.upgrade") }, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			old := w.oldInstall()
			w.must()
			first := w.set()
			w.version("two")
			test.breaks(w)
			code, output := w.run()
			test.repairs(w)
			if changed := !w.set().equal(first); code != 2 || changed != test.placed {
				t.Fatalf("exit %d, changed %v\n%s", code, changed, output)
			}
			w.checked()
			if test.placed {
				if got := w.must("--rollback"); got != "CI Scope: took back the upgrade that was interrupted\n" {
					t.Errorf("printed %q", got)
				}
				w.same(first, "taken back")
			}
			w.must("--rollback")
			w.same(old, "rolled back")
			w.must("--rollback")
			w.same(first, "and forward")
		})
	}
}

func (w world) chmod(mode os.FileMode) {
	w.t.Helper()
	if err := os.Chmod(w.hooks, mode); err != nil {
		w.t.Fatal(err)
	}
}

func TestARollbackToTheInstalledHooksIsRefused(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.must()
	w.remove(".ci-scope/bin/rollback")
	if err := w.store().save(rollbackFolder, w.set()); err != nil {
		t.Fatal(err)
	}
	w.refused("the saved hooks are the ones that are installed", "--rollback")
}

func TestHooksWithoutGoCanBePutBack(t *testing.T) {
	w := newWorld(t) // install_hooks.py on a Mac without Go: new hooks, the Python wrapper, no ci-scope
	w.oldInstall()
	script := w.read(".ci-scope/gates/scripts/hooks/ci-scope-hook")
	w.write("hooks/pre-push", script)
	w.remove("hooks/ci-scope", "hooks/pre-commit")
	w.write("shared-hook", script)
	if err := os.Symlink(filepath.Join(w.home, "shared-hook"), filepath.Join(w.hooks, "pre-commit")); err != nil {
		t.Fatal(err)
	}
	before := w.set()
	w.checked()
	w.killedEverywhere("", func() {})
	w.killedEverywhere("--rollback", func() {})
	w.same(before, "rolled back")
	w.checked()
}

func TestALinkToAnOldHookIsAnOldHook(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	for _, name := range hookNames {
		w.write("old-"+name, w.read("hooks/"+name))
		w.remove("hooks/" + name)
		if err := os.Symlink("../old-"+name, filepath.Join(w.hooks, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got := w.set().order(w.hooks); got[len(got)-1] != "ci-scope" {
		t.Errorf("order %v: the old ci-scope has no check, and the hooks do not need it", got)
	}
}

func TestNewHooksNeedTheirCiScopeFirst(t *testing.T) {
	w := newWorld(t) // install_hooks.py after an upgrade: new hooks, the Python wrapper and a ci-scope with a check
	w.oldInstall()
	for _, name := range hookNames {
		w.write("hooks/"+name, w.read(".ci-scope/gates/scripts/hooks/ci-scope-hook"))
	}
	if got := w.set().order(w.hooks); got[0] != "ci-scope" {
		t.Errorf("order %v: the hooks would start the ci-scope that was there before", got)
	}
}
