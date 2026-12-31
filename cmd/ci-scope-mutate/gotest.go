// One run of go test: which tests failed, whether the code compiled, and its time limit.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	timedOut       = "<timeout>" // stands for the test names when a run had to be stopped from outside
	notRun         = "::<tests did not run>"
	unmutatedLimit = 5 * time.Minute // for the tests of one package, as go test's -timeout
)

// wholeLimit is for all of go test: compiling, and what hangs outside a test binary. Only a test changes it.
var wholeLimit = 30 * time.Minute

// outcome is what one run of the tests said.
type outcome struct {
	failed      []string // package::test
	ran         []string // package::test, without subtests: passed or skipped
	passed      int
	slowest     time.Duration // of its packages, without compiling
	notCompiled bool
}

// background lowers the priority of go test and all it starts: the checks of a pull request on the same Mac go first, and
// a run still uses every free core. taskpolicy -b would not: it keeps a process on the slow cores. Only --full-priority
// empties it.
var background = []string{"/usr/bin/nice", "-n", "20"}

// goCommand runs the go tool in dir in a process group of its own, so that stopping it also stops the tests and
// what they started.
func goCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	line := slices.Concat(background, []string{"go"}, args)
	command := exec.CommandContext(ctx, line[0], line[1:]...)
	command.Dir = dir
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	command.WaitDelay = 5 * time.Second
	return command
}

// workFolder makes the folder for the work of one go command, as GOTMPDIR: a go that is killed leaves its files there.
// The path is absolute: go runs in another folder. The function removes it, for after the last process of the command
// has ended. What cannot be removed stays and is told: that says nothing about a mutant.
func workFolder() (string, func(), error) {
	made, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "mutate-")
	if err != nil {
		return "", nil, err
	}
	remove := func() {
		if err := os.RemoveAll(made); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "ci-scope-mutate: a temporary folder is left:", err)
		}
	}
	work, err := filepath.Abs(made)
	if err != nil {
		remove()
		return "", nil, err
	}
	return work, remove, nil
}

// useSavedWorkFolder sets GOTMPDIR to what go env -w saved, which only go itself reads: once, for all of the run. This go
// builds nothing, so it needs no work folder of its own.
func useSavedWorkFolder(ctx context.Context, dir string) error {
	if os.Getenv("GOTMPDIR") != "" {
		return nil
	}
	saved, err := goCommand(ctx, dir, "env", "GOTMPDIR").Output()
	if err != nil {
		return fmt.Errorf("go env GOTMPDIR: %w", reason(err))
	}
	return os.Setenv("GOTMPDIR", strings.TrimSpace(string(saved)))
}

// goTest is runTests with a work folder of its own.
func goTest(ctx context.Context, dir string, limit time.Duration) (outcome, error) {
	work, removeWork, err := workFolder()
	if err != nil {
		return outcome{}, err
	}
	defer removeWork()
	return runTests(ctx, dir, work, limit)
}

// runTests runs the tests of dir and the folders under it. limit is for the tests of each package; 0
// is the unmutated run: unmutatedLimit. No process uses work any more when it returns.
func runTests(ctx context.Context, dir, work string, limit time.Duration) (outcome, error) {
	if dir == "" { // os/exec would take the current folder: in a test of this package, the package itself
		return outcome{}, errors.New("go test is not started: no folder given")
	}
	names, err := nextRun()
	if err != nil {
		return outcome{}, err
	}
	// Vet would fail a package without running its tests: such a mutant would look caught.
	// Cached results would stand for a mutant that a test sees only through a program it builds and runs.
	args := []string{"test", "-json", "-vet=off", "-count=1"}
	if limit == 0 {
		limit = unmutatedLimit
	}
	whole, cancel := context.WithTimeout(ctx, wholeLimit+2*limit)
	defer cancel()
	runCtx, stop := context.WithCancel(whole)
	defer stop()
	command := goCommand(runCtx, dir, append(args, "-timeout="+limit.String(), "./...")...)
	command.Env = append(os.Environ(), "GOTMPDIR="+work, runNames+"="+strings.Join(names, "/"))
	name := names[len(names)-1]
	command.Cancel = func() error { stopRun(command.Process.Pid, name); return nil }
	// go test ends a test binary at its limit; stop is for one it cannot end. Both leave out compiling, which takes
	// as long as the machine is busy.
	report := events{limit: 2 * limit, stop: stop}
	defer report.stopTimers()
	var problems bytes.Buffer
	command.Stdout, command.Stderr = &report, &problems
	if err := command.Start(); err != nil {
		return outcome{}, err
	}
	err = command.Wait()
	stopRun(command.Process.Pid, name) // what a test left running
	if ctx.Err() != nil {
		return outcome{}, errors.New("interrupted")
	}
	if whole.Err() != nil {
		return outcome{}, fmt.Errorf("go test did not end within %s", wholeLimit+2*limit)
	}
	if runCtx.Err() != nil {
		return outcome{failed: []string{timedOut}}, nil
	}
	result := report.outcome()
	if command.ProcessState.ExitCode() != 0 && len(result.failed) == 0 && !result.notCompiled {
		return outcome{}, fmt.Errorf("go test gave no result: %w: %s", err, strings.TrimSpace(problems.String()))
	}
	return result, nil
}

// events reads the output of go test -json as it comes and keeps only results.
type events struct {
	partial []byte
	tests   []string // failed, package::test
	broken  []string // failed packages
	result  outcome

	limit  time.Duration // from the start of a test binary to its end
	stop   func()
	timers map[string]*time.Timer // of the test binaries that run now, by package
}

func (e *events) stopTimers() {
	for _, timer := range e.timers {
		timer.Stop()
	}
}

func (e *events) Write(data []byte) (int, error) {
	e.partial = append(e.partial, data...)
	for {
		line, rest, found := bytes.Cut(e.partial, []byte("\n"))
		if !found {
			return len(data), nil
		}
		e.read(line)
		e.partial = rest
	}
}

func (e *events) read(line []byte) {
	var event struct {
		Action, Package, Test, FailedBuild string
		Elapsed                            float64
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	if event.Test == "" && event.Package != "" {
		e.time(event.Action, event.Package, event.Elapsed)
	}
	if finished := event.Action == "pass" || event.Action == "skip"; finished && event.Test != "" && !strings.Contains(event.Test, "/") {
		e.result.ran = append(e.result.ran, event.Package+"::"+event.Test)
	}
	switch {
	case event.FailedBuild != "":
		e.result.notCompiled = true
	case event.Action == "pass" && event.Test != "":
		e.result.passed++
	case event.Action == "fail" && event.Test != "":
		e.tests = append(e.tests, event.Package+"::"+event.Test)
	case event.Action == "fail" && event.Package != "":
		e.broken = append(e.broken, event.Package)
	}
}

// time follows the test binary of a package: go test says start when it starts one, after compiling.
func (e *events) time(action, pkg string, seconds float64) {
	switch action {
	case "start":
		if e.timers == nil {
			e.timers = map[string]*time.Timer{}
		}
		e.timers[pkg] = time.AfterFunc(e.limit, e.stop)
	case "pass", "fail", "skip":
		if timer := e.timers[pkg]; timer != nil {
			timer.Stop()
		}
		e.result.slowest = max(e.result.slowest, time.Duration(seconds*float64(time.Second)))
	}
}

// outcome names each failure once: the subtest rather than the test around it, and a package only when it failed
// outside its tests.
func (e *events) outcome() outcome {
	result := e.result
	for _, name := range e.tests {
		inside := func(other string) bool { return strings.HasPrefix(other, name+"/") }
		if !slices.ContainsFunc(e.tests, inside) {
			result.failed = append(result.failed, name)
		}
	}
	for _, name := range e.broken {
		inside := func(test string) bool { return strings.HasPrefix(test, name+"::") }
		if !slices.ContainsFunc(e.tests, inside) {
			result.failed = append(result.failed, name+"::<package>")
		}
	}
	return result
}
