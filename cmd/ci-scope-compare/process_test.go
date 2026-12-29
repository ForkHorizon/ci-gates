// What a side leaves running, and what is not the side's.
package main

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// alive is false for a killed child of this test that nobody waited for: a signal 0 would still reach it.
func alive(t *testing.T, pid int) bool {
	t.Helper()
	all, err := processes()
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(all, func(one process) bool { return one.pid == pid })
}

// waitsForAShell is a script that ends when a process of the test is in its folder, which the test gets.
func (w *world) waitsForAShell() (string, <-chan *exec.Cmd) {
	t := w.t
	opened := make(chan *exec.Cmd, 1)
	go func() {
		defer close(opened)
		for t.Context().Err() == nil {
			if raw, err := os.ReadFile(w.path("where")); err == nil {
				shell := exec.Command("/bin/sleep", "600")
				shell.Dir = strings.TrimSpace(string(raw))
				if err := shell.Start(); err != nil {
					t.Error(err)
				}
				opened <- shell
				if err := os.WriteFile(w.path("go"), nil, 0o600); err != nil {
					t.Error(err)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return "pwd > " + w.path("where.new") + " && mv " + w.path("where.new") + " " + w.path("where") +
		"\nfor i in $(seq 600); do [ -e " + w.path("go") + " ] && break; sleep 0.1; done\n", opened
}

// The owner may open a shell in the folder of a running comparison.
func TestAProcessOfSomebodyElseSurvives(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	script, opened := w.waitsForAShell()
	w.sides(script+"seen=old\n"+result, "seen=new\n"+result)
	code, summary, _ := w.run("--mode", "manual-push")
	shell := <-opened
	if shell == nil || shell.Process == nil {
		t.Fatal("no shell was opened")
	}
	if !alive(t, shell.Process.Pid) || code != 1 || !strings.Contains(summary, "which are left alone: ["+strconv.Itoa(shell.Process.Pid)+"]") {
		t.Errorf("exit %d\n%s", code, summary)
	}
	if err := shell.Process.Kill(); err != nil {
		t.Error(err)
	}
	if err := shell.Wait(); err == nil || err.Error() != "signal: killed" {
		t.Error(err)
	}
}

// What is left alone stays, and the next comparisons have nothing to do with it.
func TestWhatIsLeftAloneIsOneError(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.pull(2, w.commit("b.txt", "second"))
	w.pull(3, w.commit("c.txt", "third"))
	script, opened := w.waitsForAShell()
	w.sides("seen=x\n"+result, "[ -e b.txt ] || {\n"+script+"}\nseen=x\n"+result)
	code, summary, _ := w.run("--mode", "manual-push", "--jobs", "1")
	shell := <-opened
	if shell == nil || shell.Process == nil {
		t.Fatal("no shell was opened")
	}
	if !alive(t, shell.Process.Pid) || code != 1 || !strings.Contains(summary, "\n2 runs compared, 0 unexplained differences, 1 errors.") ||
		strings.Count(summary, "which are left alone") != 1 || !strings.Contains(summary, "- demo #1 ") {
		t.Errorf("exit %d\n%s", code, summary)
	}
	if err := shell.Process.Kill(); err != nil {
		t.Error(err)
	}
	_ = shell.Wait() // it was killed
}

// A process that left its parent at once and whose environment the system hides cannot be told from somebody else's.
func TestAProcessThatHidIsNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.sides(pathScript, `perl -MPOSIX -e 'fork and exit; POSIX::setsid(); exec @ARGV' `+w.recorded("hidden")+" >/dev/null 2>&1 </dev/null\n"+pathScript)
	_, summary, _ := w.run("--mode", "manual-push")
	_, rest, named := strings.Cut(summary, "which are left alone: [")
	text, _, _ := strings.Cut(rest, "]")
	pid, err := strconv.Atoi(text)
	if !named { // seen before its parent ended, so it was killed
		if !strings.Contains(summary, "left processes behind, which are killed now") {
			t.Error(summary)
		}
		return
	}
	if own := w.running("hidden"); err != nil || len(own) != 1 || own[0] != pid {
		t.Fatalf("%v, %v\n%s", err, own, summary)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Error(err)
	}
}

func TestOnlyWhatDescendsFromASideIsItsOwn(t *testing.T) {
	t.Parallel()
	kin := newFamily(10)
	side := process{10, os.Getpid(), 10, "a"}
	child, session := process{11, 10, 10, "a"}, process{12, 11, 12, "b"}
	other, stranger := process{20, 1, 20, "a"}, process{21, 20, 20, "b"}
	pids := func(all ...process) (found []int) {
		for _, one := range kin.learn(all) {
			found = append(found, one.pid)
		}
		return found
	}
	if got := pids(session, side, child, other, stranger); len(got) != 3 {
		t.Errorf("%v", got)
	}
	late := process{13, 1, 12, "c"} // its parent ended, but not the group
	if got := pids(process{11, 1, 11, "z"}, process{12, 1, 12, "b"}, late, other); len(got) != 2 || got[0] != 12 || got[1] != 13 {
		t.Errorf("the number of a process that ended was given again: %v", got)
	}
	if got := pids(process{12, 1, 12, "y"}, process{14, 12, 12, "y"}); len(got) != 0 {
		t.Errorf("the number of a group was given again: %v", got)
	}
	if got := pids(process{13, 1, 12, "z"}); len(got) != 0 {
		t.Errorf("the number of a group was given again, and its new leader ended: %v", got)
	}
}

func TestTheMarkIsReadFromTheEnvironmentOnly(t *testing.T) {
	t.Parallel()
	mark := t.TempDir()
	program, err := os.Executable() // not one of the system's, which hides its environment
	if err != nil {
		t.Fatal(err)
	}
	side := t.TempDir() + "/side"
	if err := os.WriteFile(side, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	orders := t.TempDir() + "/orders"
	raw := compact(map[string]any{"rules": []rule{{Tool: "x", Hang: 600}}, "side": side, "log": t.TempDir() + "/log"})
	if err := os.WriteFile(orders, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	start := func(env string, args ...string) int {
		command := exec.Command(program, append([]string{"stub", orders, "x"}, args...)...)
		command.Env = []string{env}
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
		return command.Process.Pid
	}
	ours := start(markName + "=" + mark)
	start("A=b", markName+"="+mark)
	start(markName + "=" + mark + "0")
	all, err := processes()
	if err != nil {
		t.Fatal(err)
	}
	if found, err := marked(all, mark); err != nil || len(found) != 1 || found[0].pid != ours {
		t.Errorf("%v: %+v, not %d", err, found, ours)
	}
}

// The limit is for the side: here only the look for what it left takes longer.
func TestCleaningUpIsNotInTheLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m, err := newMachine(options{oldGates: w.path("old"), newBin: w.path("new"), timeout: 8 * time.Second}, stubRules{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = removeAll(m.work) }()
	place, err := m.slot(0)
	if err != nil {
		t.Fatal(err)
	}
	w.write("lsof", "#!/bin/sh\nsleep 9\nexec "+quote(m.real["lsof"])+` "$@"`+"\n", 0o700)
	m.real["lsof"] = w.path("lsof")
	if left, err := place.start(t.Context(), place.folder, []string{"/usr/bin/true"}, nil); err != nil || left.exit != 0 || left.behind != "" {
		t.Errorf("%v %+v", err, left)
	}
}

// With "| head -1" the output is closed after the first line of progress.
func TestAClosedOutputIsAStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.pull(2, w.commit("b.txt", "second"))
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(w.path("tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	line := quote(program)
	for _, arg := range w.args() {
		line += " " + quote(arg)
	}
	command := exec.Command("/bin/bash", "-c", line+" 2>&1 | head -1; echo exit ${PIPESTATUS[0]}")
	command.Env = append(os.Environ(), "TMPDIR="+w.path("tmp"))
	output, err := command.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(output), "[1/8] ") || !strings.HasSuffix(string(output), "\nexit 2\n") {
		t.Errorf("%v: %s", err, output)
	}
	if summary := w.read("out/summary.md"); !strings.Contains(summary, "\nPARTIAL, only ") {
		t.Error(summary)
	}
	if left, err := os.ReadDir(w.path("tmp")); err != nil || len(left) != 0 {
		t.Errorf("%v: left %v", err, left)
	}
}

// Like nohup, which would be undone by asking for the signal.
func TestAnIgnoredSignalDoesNotStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A terminal that closes signals only this group: each side has one of its own.
	w.write("signal", "kill -HUP $(cat "+quote(w.path("tool"))+")\n"+pathScript, 0o600)
	w.sides(". "+quote(w.path("signal"))+"\n", pathScript)
	line := `trap "" HUP; echo $$ > ` + quote(w.path("tool")) + "; exec " + quote(program)
	for _, arg := range append(w.args(), "--mode", "hook-push", "--mode", "manual-push") {
		line += " " + quote(arg)
	}
	if output, err := exec.Command("/bin/sh", "-c", line).CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, output)
	}
	if summary := w.read("out/summary.md"); !strings.Contains(summary, "\n2 runs compared, 0 unexplained differences, 0 errors.") {
		t.Error(summary)
	}
}

func TestTheOldGatesMayBeALink(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := os.Symlink(w.path("old"), w.path("link")); err != nil {
		t.Fatal(err)
	}
	if code, stderr := w.start(t.Context(), "--mode", "manual-push", "--old-gates", w.path("link")); code != 0 {
		t.Errorf("exit %d, %s", code, stderr)
	}
}
