// Tests that a run never tests this package without end and leaves no process behind.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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

// standIn makes a "go" that writes down and refuses each go test in folder and hands all else to the real one, so
// that a broken guard cannot fill the machine. It gives the PATH to use and the calls refused so far.
func standIn(t *testing.T, folder string) (string, func() []string) {
	t.Helper()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	if folder, err = filepath.EvalSymlinks(folder); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	write(t, filepath.Join(bin, "go"), fmt.Sprintf(`#!/bin/sh
if [ "$1" = test ] && [ "$(pwd -P)" = '%s' ]; then
	echo "$%s $*" >> '%s'
	exit 1
fi
exec '%s' "$@"
`, folder, runNames, log, realGo))
	if err := os.Chmod(filepath.Join(bin, "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin + string(os.PathListSeparator) + os.Getenv("PATH"), func() []string {
		data, err := os.ReadFile(log)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return slices.Collect(strings.Lines(string(data)))
	}
}

func TestNoFolderStartsNothing(t *testing.T) {
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	path, calls := standIn(t, here)
	t.Setenv("PATH", path)
	t.Setenv(runNames, "")
	if _, err := goTest(t.Context(), "", 0); err == nil || !strings.Contains(err.Error(), "no folder given") {
		t.Errorf("error %v", err)
	}
	expect(t, calls())
}

func TestTheThirdRunInsideAnotherIsRefused(t *testing.T) {
	dir := weak(t)
	path, calls := standIn(t, dir)
	t.Setenv("PATH", path)
	for outer, names := range map[string]int{"": 1, "first": 2, "first/second": 0, "first/second/third": 0} {
		t.Setenv(runNames, outer)
		before := len(calls())
		_, err := goTest(t.Context(), dir, 0)
		started := calls()[before:]
		if names == 0 {
			if err == nil || !strings.Contains(err.Error(), "go test is not started") || len(started) > 0 {
				t.Errorf("inside %q: started %q, error %v", outer, started, err)
			}
			continue
		}
		if len(started) != 1 {
			t.Fatalf("inside %q: started %q, error %v", outer, started, err)
		}
		// The unmutated run has a limit of its own, and what it starts sees one name more.
		passed, args, _ := strings.Cut(started[0], " ")
		if !strings.HasPrefix(passed, outer) || len(strings.Split(passed, "/")) != names ||
			!strings.Contains(args, " -count=1 -timeout=5m0s ") {
			t.Errorf("inside %q: started %q", outer, started)
		}
	}
}

// ownGroup is a test file whose leave starts a process in a group of its own, as goCommand does.
const ownGroup = `package weak

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func init() {
	if os.Getenv("LEFT_BEHIND") != "" {
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
}

func leave() {
	command := exec.Command(os.Args[0])
	command.Env = append(os.Environ(), "LEFT_BEHIND=1")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		panic(err)
	}
	pid := []byte(strconv.Itoa(command.Process.Pid))
	if os.WriteFile("pid.tmp", pid, 0o644) != nil || os.Rename("pid.tmp", "pid") != nil {
		panic("no pid file")
	}
}

`

func TestAProcessInItsOwnGroupEndsWithTheRun(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		limit     time.Duration
		code      string
		interrupt bool
	}{
		"the tests pass":        {time.Minute, "func TestLeave(t *testing.T) { leave() }\n", false},
		"go test ends it":       {8 * time.Second, "func TestLeave(t *testing.T) {\n\tleave()\n\tfor {\n\t}\n}\n", false},
		"go test cannot end it": {10 * time.Second, "func init() {\n\tleave()\n\tfor {\n\t}\n}\n\nfunc TestNone(t *testing.T) {}\n", false},
		"interrupted":           {time.Minute, "func TestLeave(t *testing.T) {\n\tleave()\n\tfor {\n\t}\n}\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := weak(t)
			write(t, filepath.Join(dir, "leave_test.go"), ownGroup+test.code)
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			if test.interrupt {
				go func() {
					for ctx.Err() == nil {
						if _, err := os.Stat(filepath.Join(dir, "pid")); err == nil {
							interrupt()
						}
						time.Sleep(10 * time.Millisecond)
					}
				}()
			}
			if _, err := goTest(ctx, dir, test.limit); (err != nil) != test.interrupt {
				t.Errorf("error %v", err)
			}
			text, err := os.ReadFile(filepath.Join(dir, "pid"))
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(string(text))
			if err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(time.Minute); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatalf("process %d is still there", pid)
				}
			}
		})
	}
}

// The mutant that once filled the machine: with it the tests of this package ran go test on the package itself.
func TestTheTestsNeverTestTheirOwnPackage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(".")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "go.mod"), "module example.com/copy\n\ngo 1.26\n")
	text, err := os.ReadFile("target.go")
	if err != nil {
		t.Fatal(err)
	}
	const original, mutant = "return found.Dir, opened, unlock, nil", `return "", opened, unlock, nil`
	if strings.Count(string(text), original) != 1 {
		t.Fatalf("target.go no longer has %q", original)
	}
	write(t, filepath.Join(dir, "target.go"), strings.Replace(string(text), original, mutant, 1))
	path, calls := standIn(t, dir)
	if out, err := goCommand(t.Context(), dir, "test", "-c", "-o", "copy.test", ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	command := exec.CommandContext(t.Context(), filepath.Join(dir, "copy.test"),
		"-test.run=^(TestTheWeakTestIsFound|TestAWrongCallIsRefused)$", "-test.timeout=10m")
	command.Dir, command.Env = dir, append(os.Environ(), "PATH="+path)
	out, err := command.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "no folder given") {
		t.Errorf("the mutant is not caught: %v: %s", err, out)
	}
	expect(t, calls())
}

func TestARunIsItsGroupItsNameAndAllBelowThem(t *testing.T) {
	table := processes{
		byParent: map[int][]int{1: {10, 20, 30, 40}, 10: {11}, 11: {12}, 30: {31}},
		byGroup:  map[int][]int{10: {10, 11}, 12: {12, 13}, 20: {20}, 30: {30, 31}, 40: {40}},
		byRun:    map[string][]int{"mine": {20}, "other": {30}},
	}
	found := table.of(10, "mine")
	slices.Sort(found)
	if want := []int{10, 11, 12, 13, 20}; !slices.Equal(found, want) {
		t.Errorf("got %v, want %v", found, want)
	}
}
