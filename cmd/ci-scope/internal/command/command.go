// One external command, from its start to what is left of it.
package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// How a command ended.
const (
	OK         = "ok"
	Failed     = "failed"
	KilledSize = "killed-size" // its output passed the capture limit
	KilledTime = "killed-time" // it passed the time limit, or its context ended
	NotStarted = "not-started"
)

const (
	maxOutput  = 16_000 // characters kept: enough for the failure digest to see every reported location
	maxCapture = 64 << 20
	timeLimit  = 30 * time.Minute
	lookGap    = 50 * time.Millisecond // between two looks at the output; the end of a command is not waited for this way
	inputDelay = 5 * time.Second       // for an input that a process left behind keeps open
	stuckDelay = 4 * time.Second       // for the end of a command that cannot be killed
	noResult   = 127
)

var (
	errSize = errors.New("the output passed the capture limit")
	errTime = errors.New("the time limit passed")
)

// Spec is one command of a check.
type Spec struct {
	Argv         []string // a bare program name is looked up in this process's PATH, also with Env set
	Dir          string   // a relative folder of the PATH is one of this folder
	Check        string   // the id every event carries
	Index, Total int      // the command's place among the check's commands, from 1

	// Scripts is the scripts folder of the gates copy, where pytest finds CI Scope's progress plugin.
	Scripts string

	// Run waits for Activity and Line, with no limit: neither may block.

	// Activity gets the "@@activity" lines and turns on the progress of the tools; nil when nobody listens. See Listener.
	Activity io.Writer
	// Line sees every finished line of the output, bar redraws too, before Run returns; one longer than 8 MiB is cut, and
	// what follows the capture limit is not read. An event it returns is sent instead of the one the line would give.
	Line func(text string) *Event

	Stdin io.Reader // nil: no input. Run also waits for a Read that blocks, with no limit: give it a text in memory
	Env   []string  // nil: the environment of a check; else exactly this list
}

// Outcome is what is left of a command that ran.
type Outcome struct {
	Code              int    // -9 when a SIGKILL ended it; 127 when it did not start or ran too long
	Output            string // the end of stdout and stderr together, without redrawn progress bars
	Ended             string
	Started, Finished time.Time
}

// limits are changed only by tests.
type limits struct {
	capture int64
	timeout time.Duration
	after   func(time.Duration, func()) *time.Timer
	kill    func(group int) error
}

// Run runs one command in its own session and returns when it has ended.
func Run(ctx context.Context, spec Spec) Outcome {
	return run(ctx, spec, limits{maxCapture, timeLimit, time.AfterFunc, kill})
}

func run(ctx context.Context, spec Spec, limit limits) Outcome {
	outcome := Outcome{Started: time.Now()}
	outcome.Code, outcome.Output, outcome.Ended = execute(ctx, spec, limit)
	outcome.Finished = time.Now()
	running.mayReturn()
	return outcome
}

func execute(ctx context.Context, spec Spec, limit limits) (code int, output, ended string) {
	label := Label(spec.Argv)
	if len(spec.Argv) == 0 {
		return noResult, "cannot start a command without a program", NotStarted
	}
	file, err := os.CreateTemp("", "ci-scope-output-")
	if err != nil {
		return noResult, fmt.Sprintf("cannot start %s: %s", label, err), NotStarted
	}
	defer func() { _ = file.Close() }()
	if err := os.Remove(file.Name()); err != nil { // at once: nothing to clean up, however this process ends
		return noResult, fmt.Sprintf("cannot start %s: %s", label, err), NotStarted
	}

	limited, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	defer limit.after(limit.timeout, func() { stop(errTime) }).Stop()
	// The command writes to the file itself. Through a pipe node loses what it has not sent when it exits, and makes the
	// writes of other programs that share the pipe fail.
	cmd := exec.CommandContext(limited, program(spec), spec.Argv[1:]...)
	cmd.Args[0], cmd.Dir, cmd.Env = spec.Argv[0], spec.Dir, environment(spec, os.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = spec.Stdin, file, file
	// A session is a process group of its own that also has no terminal to stop at when a tool asks for a password.
	cmd.SysProcAttr, cmd.WaitDelay = &syscall.SysProcAttr{Setsid: true}, inputDelay
	killed, stuck := false, make(chan struct{})
	cmd.Cancel = func() error {
		killed = limit.kill(cmd.Process.Pid) == nil
		time.AfterFunc(stuckDelay, func() { // a command of another user: `sudo …`; one that is gone only waits for its input
			if !errors.Is(syscall.Kill(cmd.Process.Pid, 0), syscall.ESRCH) {
				close(stuck)
			}
		})
		return os.ErrProcessDone // for Wait: its error is then only that of the input
	}

	events := newRelay(spec, label)
	events.start()
	if err := running.start(cmd); err != nil {
		if ctx.Err() != nil {
			return stopped(ctx, label)
		}
		return noResult, startError(spec, err), NotStarted
	}
	sink := &capture{file: file, line: events.line}
	finish := sink.watch(limit.capture, func() { stop(errSize) }, events)
	over, inputErr := wait(cmd, stuck)
	running.forget(cmd.Process.Pid)
	finish()
	if !over {
		code, ended = ending(true, context.Cause(limited), noResult)
		return code, fmt.Sprintf("cannot stop %s: %s", label, context.Cause(limited)), ended
	}

	if output, err = sink.kept(); err != nil {
		return noResult, fmt.Sprintf("cannot read the output of %s: %s", label, err), Failed
	}
	code, ended = ending(killed, context.Cause(limited), exitCode(cmd.ProcessState))
	if ended == OK && inputErr != nil && !errors.Is(inputErr, exec.ErrWaitDelay) {
		return noResult, fmt.Sprintf("cannot read the input of %s: %s", label, inputErr), Failed
	}
	if ended != KilledTime {
		return code, output, ended
	}
	if context.Cause(limited) == errTime {
		return code, fmt.Sprintf("command timed out after %.0f seconds: %s", limit.timeout.Seconds(), label), ended
	}
	return stopped(ctx, label)
}

// wait waits for the end of a command and gives what cmd.Wait says; false when it goes on and cannot be killed.
func wait(cmd *exec.Cmd, stuck <-chan struct{}) (over bool, err error) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return true, err
	case <-stuck:
		return false, nil
	}
}

// ending is how a command ended. A killed command never passes: its children may die first, and then it still ends by
// itself, with any exit code.
func ending(killed bool, cause error, code int) (int, string) {
	switch {
	case killed && cause == errSize:
		return -int(syscall.SIGKILL), KilledSize
	case killed:
		return noResult, KilledTime
	case code == 0:
		return code, OK
	}
	return code, Failed
}

// program finds a bare program name as the command itself would, from its own folder.
func program(spec Spec) string {
	name := spec.Argv[0]
	if strings.Contains(name, "/") {
		return name
	}
	path, set := os.LookupEnv("PATH")
	if !set {
		path = "/bin:/usr/bin" // as Python
	}
	for _, folder := range filepath.SplitList(path) {
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(spec.Dir, folder)
		}
		if file, err := filepath.Abs(filepath.Join(folder, name)); err == nil {
			if found, err := exec.LookPath(file); err == nil {
				return found
			}
		}
	}
	return name
}

func stopped(ctx context.Context, label string) (int, string, string) {
	return noResult, fmt.Sprintf("command stopped (%s): %s", context.Cause(ctx), label), KilledTime
}

// startError names the program and what the system said. The system blames the program for a missing folder too.
func startError(spec Spec, err error) string {
	if _, missing := os.Stat(spec.Dir); spec.Dir != "" && missing != nil {
		err = missing
	}
	var lookup *exec.Error
	var path *fs.PathError
	if errors.As(err, &lookup) {
		err = lookup.Err
	} else if errors.As(err, &path) && path.Op == "fork/exec" {
		err = path.Err
	}
	return "cannot start " + strconv.Quote(spec.Argv[0]) + ": " + err.Error()
}

// exitCode is the code Python gives a process: the signal's number below zero when one ended it.
func exitCode(state *os.ProcessState) int {
	if state == nil {
		return noResult
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return -int(status.Signal())
	}
	return state.ExitCode()
}
