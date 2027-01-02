// An upgrade or rollback that is killed: the hooks run a check all the time, and no set is lost.
package upgrade

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// snapshot keeps the hooks and the store, and returns what puts them back.
func (w world) snapshot() func() {
	w.t.Helper()
	kept := w.t.TempDir()
	places := map[string]string{"hooks": w.hooks, "bin": w.bin}
	move := func(from, to string) {
		w.t.Helper()
		if _, err := os.Stat(from); err != nil {
			return
		}
		if output, err := exec.Command("cp", "-RPp", from, to).CombinedOutput(); err != nil {
			w.t.Fatalf("%v: %s", err, output)
		}
	}
	for name, place := range places {
		move(place, filepath.Join(kept, name))
	}
	return func() {
		w.t.Helper()
		for name, place := range places {
			if err := os.RemoveAll(place); err != nil {
				w.t.Fatal(err)
			}
			move(filepath.Join(kept, name), place)
		}
	}
}

// checked runs both hooks as git does. Each has to run one check, of a program that knows the command.
func (w world) checked() {
	w.t.Helper()
	for hook, tier := range map[string]string{"pre-commit": "commit", "pre-push": "push"} {
		w.remove("out/ran")
		command := exec.Command(filepath.Join(w.hooks, hook))
		command.Dir = filepath.Join(w.home, "repo")
		command.Stdin = strings.NewReader("refs/heads/a 1 refs/heads/a 0\n")
		output, err := command.CombinedOutput()
		ran := w.read("out/ran")
		if err != nil || strings.Count(ran, "\n") != 1 || !strings.HasSuffix(ran, "--hook --tier "+tier+"\n") {
			w.t.Errorf("%s: %v, the check: %q\n%s", hook, err, ran, output)
		}
	}
}

// killedEverywhere kills the command after each of its changes in turn and calls test with what is left.
func (w world) killedEverywhere(args string, test func()) {
	w.t.Helper()
	restore := w.snapshot()
	for step := 1; ; step++ {
		restore()
		output, err := w.process(step, args).CombinedOutput()
		if err == nil {
			if step < 8 { // two sets, four files, the rollback set, the journal
				w.t.Errorf("only %d steps", step-1)
			}
			return
		}
		if !strings.Contains(err.Error(), "killed") {
			w.t.Fatalf("step %d: %v\n%s", step, err, output)
		}
		w.checked()
		test()
		if w.t.Failed() {
			w.t.Fatalf("killed after step %d of upgrade %s", step, args)
		}
	}
}

func TestAnUpgradeKilledAtAnyStep(t *testing.T) {
	for _, name := range []string{"from Python", "from Go"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			before, older := w.oldInstall(), hookSet(nil)
			if name == "from Go" {
				w.must()
				before, older = w.set(), before
			}
			third := w.version("three")
			w.version("two")
			restore := w.snapshot()
			w.must()
			after := w.set()
			restore()
			w.killedEverywhere("", func() {
				killed := w.snapshot()
				w.must()
				w.same(after, "upgraded again")
				w.must("--rollback")
				w.same(before, "upgraded again and rolled back")

				killed()
				start := w.set()
				switch code, output := w.run("--rollback"); {
				case !start.equal(before): // some or all files were the new ones
					w.same(before, "rolled back: "+output)
				case older != nil: // the upgrade had changed nothing: this is a rollback of the one before
					w.same(older, "rolled back")
				case code != 2:
					t.Errorf("exit %d without a rollback set", code)
				}
				if start.equal(after) {
					w.must("--rollback")
					w.same(after, "rolled back and forward")
				}

				killed()
				if older == nil || w.set().equal(after) {
					return // the other case covers it; and a complete upgrade is the start of the next one
				}
				w.git(w.gates, "checkout", "-q", third)
				w.must()
				w.must("--rollback")
				w.same(before, "another version and a rollback")
				w.git(w.gates, "checkout", "-q", "-")
			})
		})
	}
}

func TestARollbackKilledAtAnyStep(t *testing.T) {
	for _, name := range []string{"to Python", "to Go"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			want := w.oldInstall()
			w.must()
			before := w.set()
			if name == "to Go" {
				w.must("--rollback")
				want, before = before, want
			}
			w.version("two")
			w.killedEverywhere("--rollback", func() {
				killed := w.snapshot()
				left := w.exists(".ci-scope/bin/" + rollbackJournal)
				if left || !w.set().equal(want) { // else it was complete, and the next one goes forward
					w.must("--rollback")
					w.same(want, "rolled back again")
				}
				w.must("--rollback")
				w.same(before, "and forward")

				killed()
				if changed := !w.set().equal(before); changed {
					w.must()
					w.must("--rollback")
					w.same(want, "upgraded and rolled back")
				}
			})
		})
	}
}

func TestAnInstallAfterAKilledUpgradeIsKept(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	if err := w.process(5, "").Run(); err == nil { // two of the four files are replaced
		t.Fatal("not killed")
	}
	w.remove("hooks/ci-scope")
	w.write("hooks/ci-scope", binaryStub+"# installed since\n")
	installed := w.set()
	w.must()
	w.must("--rollback")
	w.same(installed, "rolled back")
}

func TestAnUpgradeKilledDuringTheBuild(t *testing.T) {
	w := newWorld(t)
	old := w.oldInstall()
	w.write("out/hang", "")
	command := w.process(0, "")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(time.Minute); !w.exists("out/building"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no build started")
		}
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
	if build, err := strconv.Atoi(strings.TrimSpace(w.read("out/building"))); err != nil || syscall.Kill(build, syscall.SIGKILL) != nil { // it goes on without its parent
		t.Errorf("the build is gone: %v", err)
	}
	w.same(old, "after the kill")
	if version := ".ci-scope/bin/" + w.git(w.gates, "rev-parse", "HEAD"); w.exists(version) {
		t.Error("half a binary has the name of a whole one")
	}
	w.checked()
	w.remove("out/hang")
	w.must()
	w.checked()
	if left, _ := filepath.Glob(filepath.Join(w.bin, ".build*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	w.must("--rollback")
	w.same(old, "after the rollback")
}
