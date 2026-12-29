// Tests that signals, a parent that ends and a kill never lose the original, on the tool as a process of its own.
package main

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startTool starts the command with the arguments for dir and waits until a mutant is in place. The channel is closed
// when the command has ended: one that ends before that fails the test at once.
func startTool(t *testing.T, dir string, command ...string) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	started := exec.Command(command[0], append(command[1:], "--pkg", dir, "--out", filepath.Join(t.TempDir(), "out.jsonl"))...)
	started.Env = append(os.Environ(), asTool+"=1")
	// A signal this process ignores, as in the background of a shell, is ignored in the tool too: unless handled here.
	handled := make(chan os.Signal, 1)
	signal.Notify(handled, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	err := started.Start()
	signal.Stop(handled)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = started.Process.Kill() })
	ended := make(chan struct{})
	go func() {
		_ = started.Wait()
		close(ended)
	}()
	path := filepath.Join(dir, "weak.go")
	original := contents(t, dir)[path]
	waitFor(t, "a mutant", func() bool {
		select {
		case <-ended:
			t.Fatalf("the tool ended before it changed a file: %s", started.ProcessState)
		default:
		}
		now, err := os.ReadFile(path)
		return err == nil && len(now) > 0 && string(now) != original
	})
	return started, ended
}

// waitFor only ends early: how long go takes to compile depends on what else the machine does.
func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Minute); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no " + what)
		}
	}
}

// sendUntilTheEnd sends the signal again and again: only the first may count.
func sendUntilTheEnd(command *exec.Cmd, ended <-chan struct{}, signal syscall.Signal) {
	for {
		_ = command.Process.Signal(signal)
		select {
		case <-ended:
			return
		case <-time.After(2 * time.Millisecond):
		}
	}
}

func TestEachSignalThatEndsTheToolPutsTheFileBack(t *testing.T) {
	t.Parallel()
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		t.Run(signal.String(), func(t *testing.T) {
			t.Parallel()
			dir := weak(t)
			before := contents(t, dir)
			command, ended := startTool(t, dir, os.Args[0])
			sendUntilTheEnd(command, ended, signal)
			if code := command.ProcessState.ExitCode(); code != exitInterrupted {
				t.Errorf("exit %d, want %d", code, exitInterrupted)
			}
			if after := contents(t, dir); !reflect.DeepEqual(before, after) {
				t.Errorf("files changed: %v", after)
			}
		})
	}
}

func TestAnIgnoredSignalStaysIgnored(t *testing.T) {
	t.Parallel()
	dir := weak(t)
	command, ended := startTool(t, dir, "sh", "-c", `trap "" HUP; exec "$@"`, "sh", os.Args[0]) // nohup
	if err := command.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	<-ended
	if !command.ProcessState.Success() {
		t.Error(command.ProcessState)
	}
	if done := rows(t, command.Args[len(command.Args)-1]); len(done) != 6 {
		t.Errorf("%d mutants, want all 6", len(done))
	}
}

// waitForTheEnd waits until no tool holds the lock of dir.
func waitForTheEnd(t *testing.T, dir string) {
	t.Helper()
	waitFor(t, "end of the tool", func() bool {
		module, err := os.Open(dir)
		if err != nil {
			return false
		}
		defer func() { _ = module.Close() }()
		if syscall.Flock(int(module.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return false
		}
		return syscall.Flock(int(module.Fd()), syscall.LOCK_UN) == nil
	})
}

// go run ends on a SIGTERM without passing it on.
func TestTheToolEndsWithTheGoRunThatStartedIt(t *testing.T) {
	t.Parallel()
	for name, again := range map[string]bool{"once": false, "and is told to end as well": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := weak(t)
			before := contents(t, dir)
			command, ended := startTool(t, dir, "go", "run", ".")
			tool := childOf(t, command.Process.Pid)
			if err := command.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			<-ended
			if again { // only once it ends by itself: the marker goes last
				time.Sleep(200 * time.Millisecond)
				for syscall.Kill(tool, syscall.SIGTERM) == nil {
					time.Sleep(2 * time.Millisecond)
				}
			}
			waitForTheEnd(t, dir)
			if done := rows(t, command.Args[len(command.Args)-1]); len(done) == 6 {
				t.Error("the tool went on to its last mutant")
			}
			if after := contents(t, dir); !reflect.DeepEqual(before, after) {
				t.Errorf("files changed: %v", after)
			}
		})
	}
}

func childOf(t *testing.T, parent int) int {
	t.Helper()
	children := readProcesses().byParent[parent]
	if len(children) != 1 {
		t.Fatalf("children of %d: %v", parent, children)
	}
	return children[0]
}

// A shell that ends before the tool it started, as with nohup and &: here while a mutant is in place.
func TestTheToolOutlivesAnyOtherParent(t *testing.T) {
	t.Parallel()
	dir, unchanged := weak(t), filepath.Join(t.TempDir(), "unchanged")
	source := filepath.Join(dir, "weak.go")
	write(t, unchanged, contents(t, dir)[source])
	command, ended := startTool(t, dir, "sh", "-c",
		`source=$1 unchanged=$2; shift 2; "$@" & while kill -0 $! && cmp -s "$source" "$unchanged"; do sleep 0.1; done; sleep 0.5`,
		"sh", source, unchanged, os.Args[0])
	<-ended
	waitForTheEnd(t, dir)
	if done := rows(t, command.Args[len(command.Args)-1]); len(done) != 6 {
		t.Errorf("%d mutants, want all 6", len(done))
	}
}

// Nothing can restore after SIGKILL: the original must still be on disk, in its place or kept.
func TestAKilledRunKeepsTheOriginalOnDisk(t *testing.T) {
	t.Parallel()
	dir := weak(t)
	path := filepath.Join(dir, "weak.go")
	original := contents(t, dir)[path]
	command, ended := startTool(t, dir, os.Args[0])
	if code, _, stderr := run(t, "--pkg", dir, "--out", filepath.Join(t.TempDir(), "o")); code != exitError ||
		!strings.Contains(stderr, "another run is changing files") {
		t.Errorf("a second run: exit %d, %s", code, stderr)
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-ended
	waitForTheEnd(t, dir)                   // a process it was just starting may still share its lock
	if contents(t, dir)[path] != original { // else the kill came between two mutants
		expectRefusal(t, dir, dir, original)
	}
}

// A process that is being started while a run ends has the lock for a moment too.
func TestARunLetsGoOfItsLockWhateverElseHasItOpen(t *testing.T) {
	dir := weak(t)
	_, _, unlock, err := open(t.Context(), dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	shared := shareFolder(t, dir)
	defer func() { _ = syscall.Close(shared) }()
	unlock()
	if _, _, again, err := open(t.Context(), dir, io.Discard); err != nil {
		t.Error(err)
	} else {
		again()
	}
}

// shareFolder finds this process's open file for dir and duplicates it, as fork does.
func shareFolder(t *testing.T, dir string) int {
	t.Helper()
	var wanted, found syscall.Stat_t
	if err := syscall.Stat(dir, &wanted); err != nil {
		t.Fatal(err)
	}
	for number := 3; number < 256; number++ {
		if syscall.Fstat(number, &found) == nil && found.Dev == wanted.Dev && found.Ino == wanted.Ino {
			shared, err := syscall.Dup(number)
			if err != nil {
				t.Fatal(err)
			}
			syscall.CloseOnExec(shared)
			return shared
		}
	}
	t.Fatal("the folder is not open")
	return 0
}
