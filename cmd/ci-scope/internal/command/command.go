// One external command, from its start to what is left of it.
package command

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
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
	pipeDelay  = 5 * time.Second // for a process the command left behind that keeps its output open
	noResult   = 127
)

var (
	errSize = errors.New("the output passed the capture limit")
	errTime = errors.New("the time limit passed")
)

// Spec is one command of a check.
type Spec struct {
	Argv         []string // a bare program name is looked up in this process's PATH, also with Env set
	Dir          string
	Check        string // the id every event carries
	Index, Total int    // the command's place among the check's commands, from 1

	// Scripts is the scripts folder of the gates copy, where pytest finds CI Scope's progress plugin.
	Scripts string
	// Activity gets the "@@activity" lines and turns on the progress of the tools; nil when nobody listens. See Listener.
	Activity io.Writer
	// Line sees every finished line of the output, bar redraws too, before Run returns; one longer than 64 KiB is cut. An
	// event it returns is sent instead of the one the line would give. The command waits for it once the pipe is full.
	Line func(text string) *Event

	Stdin io.Reader // nil: no input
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
	pipe    time.Duration
	after   func(time.Duration, func()) *time.Timer
}

// Run runs one command in its own session and returns when it has ended.
func Run(ctx context.Context, spec Spec) Outcome {
	return run(ctx, spec, limits{maxCapture, timeLimit, pipeDelay, time.AfterFunc})
}

func run(ctx context.Context, spec Spec, limit limits) Outcome {
	outcome := Outcome{Started: time.Now()}
	outcome.Code, outcome.Output, outcome.Ended = execute(ctx, spec, limit)
	outcome.Finished = time.Now()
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
	events := newRelay(spec, label)
	sink := &capture{file: file, limit: limit.capture, stop: stop}
	if spec.Line != nil || spec.Activity != nil {
		sink.line = events.line
	}
	cmd := exec.CommandContext(limited, spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = spec.Dir, environment(spec, os.Environ()), spec.Stdin, sink, sink
	// A session is a process group of its own that also has no terminal to stop at when a tool asks for a password.
	cmd.SysProcAttr, cmd.WaitDelay = &syscall.SysProcAttr{Setsid: true}, limit.pipe
	cmd.Cancel = func() error { return kill(cmd.Process.Pid) }

	events.start()
	if err := running.start(cmd); err != nil {
		if ctx.Err() != nil {
			return stopped(ctx, label)
		}
		return noResult, startError(spec, err), NotStarted
	}
	_ = cmd.Wait() // the process state and the sink say more than its error
	running.forget(cmd.Process.Pid)
	events.finish()

	if sink.err != nil {
		return noResult, fmt.Sprintf("cannot keep the output of %s: %s", label, sink.err), Failed
	}
	if code = exitCode(cmd.ProcessState); code == -int(syscall.SIGKILL) {
		switch cause := context.Cause(limited); {
		case cause == errSize:
			ended = KilledSize
		case cause == errTime:
			return noResult, fmt.Sprintf("command timed out after %.0f seconds: %s", limit.timeout.Seconds(), label), KilledTime
		case cause != nil:
			return stopped(ctx, label)
		}
	}
	if output, err = sink.kept(); err != nil {
		return noResult, fmt.Sprintf("cannot read the output of %s: %s", label, err), Failed
	}
	if code == 0 {
		return code, output, OK
	}
	return code, output, cmp.Or(ended, Failed)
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
	} else if errors.As(err, &path) && path.Path == spec.Argv[0] {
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
