// One external command, from its start to what is left of it.
package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// TimeLimit is how long one command may run.
const TimeLimit = 30 * time.Minute

// How a command ended.
const (
	OK         = "ok"
	Failed     = "failed"
	KilledSize = "killed-size" // its output passed the capture limit
	KilledTime = "killed-time" // it passed the time limit, or its context ended
	NotStarted = "not-started"
)

const (
	maxOutput  = result.MaxOutput // enough for the failure digest to see every reported location
	maxCapture = 64 << 20
	timeLimit  = TimeLimit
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

	// Run waits for Activity, Line and Tick, with no limit: none may block.

	// Activity gets the "@@activity" lines and turns on the progress of the tools; nil when nobody listens. See Listener.
	Activity io.Writer
	// Line sees every finished line of the output, bar redraws too, before Run returns; one longer than 8 MiB is cut, and
	// what follows the capture limit is not read. An event it returns is sent instead of the one the line would give.
	Line func(text string) *Event
	// Tick is asked after each look at the output, by the goroutine that calls Line, only while somebody listens. Its event
	// is sent after that of the lines.
	Tick func() *Event
	// Announced: Announce told already that this command starts.
	Announced bool

	Stdin io.Reader // nil: no input. Run also waits for a Read that blocks, with no limit: give it a text in memory
	Env   []string  // nil: the environment of a check; else exactly this list
	Extra []string  // set on top of the environment of a check; ignored when Env is set

	stdout *os.File // see List; nil: with stderr
}

// Outcome is what is left of a command that ran.
type Outcome struct {
	Code              int    // -9 when a SIGKILL ended it; 127 when it did not start or ran too long
	Output            string // the end of stdout and stderr together, without redrawn progress bars
	Ended             string
	Started, Finished time.Time
	Again             int // the place in its check of a command that ran for the second time, 0 for the first; set by the caller of Run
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
	file, err := outputFile()
	if err != nil {
		return noResult, fmt.Sprintf("cannot start %s: %s", label, err), NotStarted
	}
	defer func() { _ = file.Close() }()

	limited, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	defer limit.after(limit.timeout, func() { stop(errTime) }).Stop()
	p := prepare(limited, spec, file, limit)

	events := newRelay(spec, label)
	events.start()
	if err := running.start(p.cmd); err != nil {
		if ctx.Err() != nil {
			return stopped(ctx, label)
		}
		return noResult, startError(spec, err), NotStarted
	}
	sink := &capture{file: file, apart: spec.stdout, line: events.line}
	finish := sink.watch(limit.capture, func() { stop(errSize) }, events)
	over, inputErr := wait(p.cmd, p.stuck)
	killLeft(p.cmd.Process.Pid, spec, limit)
	running.forget(p.cmd.Process.Pid)
	finish()
	if !over {
		code, ended = ending(true, context.Cause(limited), noResult)
		return code, fmt.Sprintf("cannot stop %s: %s", label, context.Cause(limited)), ended
	}

	if output, err = sink.kept(); err != nil {
		return noResult, fmt.Sprintf("cannot read the output of %s: %s", label, err), Failed
	}
	code, ended = ending(p.killed, context.Cause(limited), exitCode(p.cmd.ProcessState))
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
