// What a stop, or a look that fails, leaves of the processes of a side.
package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const waits = "sleep 600"

// recorded is a command that waits, after it wrote its process number to this file of the test.
func (w *world) recorded(file string) string {
	return "/bin/sh -c " + quote("echo $$ >> "+quote(w.path(file))+"; exec "+waits)
}

// stubborn starts a process that shows nothing but its group: its parent is gone, the system hides its environment, and a
// stop misses it as it misses one that is just being started.
func (w *world) stubborn(file string) string {
	return `( (trap "" TERM; cd /; exec ` + waits + `) >/dev/null 2>&1 </dev/null & echo $! >> ` + quote(w.path(file)) + " )\n"
}

// running are the processes that wrote their numbers there and still wait.
func (w *world) running(files ...string) (found []int) {
	w.t.Helper()
	lines, err := ps("-xwwo", "pid=,command=")
	if err != nil {
		w.t.Error(err) // also called outside of the goroutine of the test
	}
	for _, file := range files {
		raw, _ := os.ReadFile(w.path(file)) // one that was stopped before it started wrote none
		for _, number := range strings.Fields(string(raw)) {
			for _, line := range lines {
				if words := strings.Fields(line); words[0] == number && strings.Join(words[1:], " ") == waits {
					pid, _ := strconv.Atoi(number)
					found = append(found, pid)
				}
			}
		}
	}
	return found
}

// noneRuns fails when one of them still runs, and ends it.
func (w *world) noneRuns(files ...string) {
	w.t.Helper()
	for _, pid := range w.running(files...) {
		w.t.Errorf("%d of %v still runs", pid, files)
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			w.t.Error(err)
		}
	}
}

// As Ctrl-C does, the signal goes to the whole process group of the tool, again and again until the tool ends.
func TestMoreSignalsDoNotEndTheCleaning(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(w.path("tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.sides(w.stubborn("hidden")+"touch "+quote(w.path("started"))+"; "+w.recorded("pids"), pathScript)
	// A shell without a terminal starts what is in its background with the signal ignored, and so all that this starts.
	heeds := []string{"-e", `$SIG{INT} = "DEFAULT"; exec @ARGV`, program}
	tool := exec.Command("/usr/bin/perl", slices.Concat(heeds, w.args(), []string{"--mode", "manual-push"})...)
	tool.Env = append(os.Environ(), "TMPDIR="+w.path("tmp"))
	tool.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := tool.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		for {
			select {
			case <-ended:
				return
			case <-time.After(100 * time.Millisecond):
			}
			if _, err := os.Stat(w.path("started")); err == nil && tool.Process.Signal(syscall.Signal(0)) == nil {
				_ = syscall.Kill(-tool.Process.Pid, syscall.SIGINT) // it may have ended just now
			}
		}
	}()
	err = tool.Wait()
	close(ended)
	if tool.ProcessState.ExitCode() != 2 {
		t.Error(err)
	}
	if summary := w.read("out/summary.md"); !strings.Contains(summary, "\nPARTIAL, only 0 of 1 runs finished") {
		t.Error(summary)
	}
	if left, err := os.ReadDir(w.path("tmp")); err != nil || len(left) != 0 {
		t.Errorf("%v: left %v", err, left)
	}
	w.noneRuns("hidden", "pids")
}

// What the tool leaves alone is named by a stop as by a normal end.
func TestAStopNamesWhatItLeavesAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	hidden := `perl -MPOSIX -e 'fork and exit; POSIX::setsid(); exec @ARGV' ` + w.recorded("hidden") + " >/dev/null 2>&1 </dev/null\n"
	w.sides(hidden+"touch "+quote(w.path("started"))+"; "+w.recorded("pids"), pathScript)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(w.path("started")); err == nil && len(w.running("hidden")) > 0 {
				stop()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	code, stderr := w.start(ctx, "--mode", "manual-push")
	summary := w.read("out/summary.md")
	want := "left processes behind, which are killed now" // when it was seen before its parent ended
	if left := w.running("hidden"); len(left) == 1 {
		want = "which are left alone: [" + strconv.Itoa(left[0]) + "]"
		if err := syscall.Kill(left[0], syscall.SIGKILL); err != nil {
			t.Error(err)
		}
	}
	if code != 2 || !strings.Contains(stderr, want) || !strings.Contains(summary, "## Left behind by the stop\n\n- demo #1 ") || !strings.Contains(summary, want) {
		t.Errorf("exit %d, no %q in\n%s\n%s", code, want, stderr, summary)
	}
	w.noneRuns("pids")
}

// The hook is killed, so it cannot say how the side ended. What it left is named all the same, and only once.
func TestWhatAKilledHookLeftIsNamed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.pull(2, w.commit("b.txt", "second"))
	script, opened := w.waitsForAShell()
	// A killed process may still notice the end of this one, until it is gone itself.
	gone := "kill -9 $PPID; for i in $(seq 600); do kill -0 $PPID 2>/dev/null || exit; sleep 0.1; done\n"
	w.sides("[ -e b.txt ] || {\n"+script+gone+"}\nseen=x\n"+result, "seen=x\n"+result)
	code, summary, _ := w.run("--mode", "hook-commit")
	shell := <-opened
	if shell == nil || shell.Process == nil {
		t.Fatal("no shell was opened")
	}
	if err := shell.Process.Kill(); err != nil {
		t.Error(err)
	}
	_ = shell.Wait() // it was killed
	if code != 1 || !strings.Contains(summary, "\n1 runs compared, 0 unexplained differences, 1 errors.") ||
		!strings.Contains(summary, "git did not run the hook to its end: ") ||
		strings.Count(summary, "which are left alone: ["+strconv.Itoa(shell.Process.Pid)+"]") != 1 {
		t.Errorf("exit %d\n%s", code, summary)
	}
}

// The output of the side is gone: that error does not hide what it left.
func TestAnotherErrorDoesNotHideWhatIsLeft(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	script, opened := w.waitsForAShell()
	w.sides(script+`rm "${TMPDIR%/tmp}/stdout"`+"\n", pathScript)
	code, summary, _ := w.run("--mode", "manual-push")
	shell := <-opened
	if shell == nil || shell.Process == nil {
		t.Fatal("no shell was opened")
	}
	if err := shell.Process.Kill(); err != nil {
		t.Error(err)
	}
	_ = shell.Wait() // it was killed
	if code != 1 || !strings.Contains(summary, "/stdout: no such file") || !strings.Contains(summary, "which are left alone: ["+strconv.Itoa(shell.Process.Pid)+"]") {
		t.Errorf("exit %d\n%s", code, summary)
	}
}

// slotFor is a place for one side, with this text of a program as lsof.
func slotFor(t *testing.T, lsof string) (*world, *slot) {
	t.Helper()
	w := newWorld(t)
	m, err := newMachine(options{oldGates: w.path("old"), newBin: w.path("new"), timeout: time.Hour}, stubRules{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := removeAll(m.work); err != nil {
			t.Error(err)
		}
	})
	place, err := m.slot(0)
	if err != nil {
		t.Fatal(err)
	}
	if lsof != "" {
		m.real["lsof"] = w.path("lsof")
		if err := os.WriteFile(m.real["lsof"], []byte("#!/bin/sh\ncd "+quote(filepath.Dir(m.real["lsof"]))+"\n"+lsof), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return w, place
}

// lsof fails: what is known without it is stopped all the same.
func TestAFailedLookStillStopsWhatIsKnown(t *testing.T) {
	t.Parallel()
	w, place := slotFor(t, "exit 1\n")
	session := `perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV' ` + w.recorded("pids") + " & sleep 2" // long enough to be seen
	left, err := place.start(t.Context(), place.folder, []string{"/bin/sh", "-c", w.stubborn("hidden") + session}, nil)
	if err == nil || !strings.Contains(err.Error(), "lsof does not list") || !strings.Contains(left.behind, "are killed now") {
		t.Errorf("%q %v", left.behind, err)
	}
	w.noneRuns("hidden", "pids")
}

// Not parallel: it takes ps from the whole program.
func TestWithoutPsTheGroupOfTheSideIsStopped(t *testing.T) {
	w, place := slotFor(t, "")
	real := lister
	lister = "/usr/bin/false"
	_, err := place.start(t.Context(), place.folder, []string{"/bin/sh", "-c", w.stubborn("hidden")}, nil)
	lister = real
	if err == nil || !strings.Contains(err.Error(), "ps does not list") {
		t.Error(err)
	}
	w.noneRuns("hidden")
}

func TestAFailedLookIsRepeated(t *testing.T) {
	t.Parallel()
	_, place := slotFor(t, "echo >> looks\n[ $(wc -l < looks) -gt 2 ] && exec /usr/sbin/lsof \"$@\"\n")
	if left, err := place.start(t.Context(), place.folder, []string{"/bin/sh", "-c", "exit 3"}, nil); err != nil || left.exit != 3 || left.behind != "" {
		t.Errorf("%+v %v", left, err)
	}
}

// A signal of the terminal goes to a process group; what the cleaning needs is in others.
func TestTheHelpersOfTheCleaningLeadTheirGroups(t *testing.T) {
	t.Parallel()
	lines, err := ps("-xwwo", "pid=,pgid=,ppid=,command=")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, line := range lines {
		words := strings.Fields(line)
		if len(words) > 5 && words[2] == strconv.Itoa(os.Getpid()) && words[3] == lister && words[5] == "pid=,pgid=,ppid=,command=" {
			found = true
			if words[0] != words[1] {
				t.Errorf("ps is in another's group: %s", line)
			}
		}
	}
	if !found {
		t.Error("ps does not list itself")
	}
	_, place := slotFor(t, "echo $$ $(/bin/ps -o pgid= -p $$) > group\n")
	if _, err := place.inside(); err == nil {
		t.Error("this lsof lists nothing")
	}
	text, err := os.ReadFile(filepath.Join(filepath.Dir(place.real["lsof"]), "group"))
	if words := strings.Fields(string(text)); err != nil || len(words) != 2 || words[0] != words[1] {
		t.Errorf("lsof is in another's group: %q %v", text, err)
	}
}
