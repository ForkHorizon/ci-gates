// The second run of a test step that failed on an overloaded Mac (owner, 2026-12-30): once, and never on a quiet one.
package schedule

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
)

const (
	notExecutable = 126 // of a shell, as 127 is "not found": nothing ran
	notFound      = 127
)

// failed notes a command that failed and runs it once more if the Mac may be why. It gives the run that counts, and what
// the check's detail has to say of the other one.
func (r Runner) failed(ctx context.Context, step stepOf, spec command.Spec, first ran) (ran, string) {
	tests := len(step.check.Spec.Steps) > 0 && first.names.Failed() && !notStarted(first)
	failure := machine.Failure{Check: spec.Check, Step: spec.Index, Tests: tests, Ran: first.tests(), Reading: r.Machine.Read(ctx)}
	if tests {
		failure.Named = first.names.Short(machine.NamedLimit)
	}
	var second ran
	repeated := false
	if tests && r.Clean != nil && failure.Reading.Overloaded() && gaveResult(first) {
		var err error
		if second, err = r.again(ctx, step, spec, first); err != nil {
			failure.NoRerun = err.Error()
		}
		repeated = err == nil
	}
	if !repeated {
		r.Machine.Add(failure)
		return first, failure.Detail()
	}

	counted := result.TestCount{Done: first.done, Expected: first.expected, Skipped: first.skipped}
	status, reason := judge(first, second)
	if status == machine.Stopped {
		reason = why(ctx, second.Outcome)
	}
	failure.Rerun = &machine.Rerun{
		Status: status, Reason: reason, Ran: second.tests(), Reading: r.Machine.Read(ctx),
		FirstFailure: result.CheckResult(spec.Check, first.Code, first.Output, counted, "").Detail,
	}
	r.Machine.Add(failure)
	switch status {
	case machine.Passed:
		step.plan.Accept()
		return second, failure.Detail()
	case machine.Failed:
		if strings.TrimSpace(second.Output) == "" { // the first failure says more
			return first, "failed twice, the second time without output"
		}
		return second, failure.Detail()
	}
	return first, failure.Detail()
}

// again cleans the checkout and runs a step a second time as a first run in a fresh clone would: after the commands of the
// checks before it. An error says why the step did not run. All of them get an empty temporary folder, and together the time
// that the first run left.
func (r Runner) again(ctx context.Context, step stepOf, spec command.Spec, first ran) (second ran, err error) {
	left, enough := r.timeLeft(ctx, first.Outcome)
	if ctx.Err() != nil {
		return second, errors.New("the run was cancelled")
	}
	if !enough {
		return second, errors.New("too little time is left")
	}
	limited, cancel := context.WithTimeout(ctx, left)
	defer cancel()
	folder, remove, err := command.TempFolder("ci-")
	if err != nil {
		return second, err
	}
	defer remove()
	if err := r.Clean(limited); err != nil {
		if limited.Err() != nil {
			err = errors.New("the clean ran out of time")
		}
		return second, err
	}
	preparation, err := r.before(limited, step)
	if err != nil {
		return second, err
	}
	for _, before := range preparation {
		earlier := r.spec(before.check, before.at)
		earlier.Extra = append(slices.Clone(earlier.Extra), "TMPDIR="+folder)
		r.hold(limited, before.check, before.at)
		id := earlier.Check // shown as part of the step: its own check has ended
		earlier.Check, earlier.Index, earlier.Total = spec.Check, spec.Index, spec.Total
		ended := command.Run(limited, earlier)
		ended.Again = before.at + 1
		r.ended(id, ended.Again, ended)
		if ended.Code != 0 {
			return second, fmt.Errorf("%s:%d, run again after the clean, %s", id, ended.Again, why(ctx, ended))
		}
	}
	spec.Extra = append(slices.Clone(spec.Extra), "TMPDIR="+folder)
	r.hold(limited, step.check, step.at)
	command.Announce(spec)
	return r.once(limited, spec, step.plan, true), nil
}

// why says how a command ended that did not pass. ctx is that of the run, without the limit of the second run.
func why(ctx context.Context, ended command.Outcome) string {
	switch {
	case ctx.Err() != nil:
		return "was cancelled"
	case ended.Ended == command.KilledTime:
		return "ran out of time"
	}
	return "failed"
}

// before are the commands that come before a step in the cleaned checkout, planned as in a fresh clone: a folder that was
// there the first time, such as node_modules, may be gone and need its install. Only checks that ran count.
func (r Runner) before(ctx context.Context, step stepOf) ([]stepOf, error) {
	checks := []Check{step.check}
	if r.ran != nil {
		checks = r.ran.checks
	}
	if r.Plan != nil {
		var err error
		if checks, err = r.Plan(ctx); err != nil {
			return nil, fmt.Errorf("the checks cannot be planned again: %w", err)
		}
	}
	var found []stepOf
	for _, check := range checks {
		commands := len(check.Commands)
		if check.Spec.ID == step.check.Spec.ID {
			commands = min(commands, step.at)
		} else if !r.ran.has(check.Spec.ID) {
			continue
		}
		for at := range commands {
			found = append(found, stepOf{check: check, at: at})
		}
	}
	return found, nil
}

// history is the checks of a run and which of them ran a command.
type history struct {
	checks []Check
	ran    sync.Map // by id
}

func (h *history) add(id string) {
	if h != nil {
		h.ran.Store(id, true)
	}
}

func (h *history) has(id string) bool {
	if h == nil {
		return false
	}
	_, ran := h.ran.Load(id)
	return ran
}

// judge says what the second run is worth, and why it does not count. It began as the first one did, so it is an honest
// run; but what no exit code tells, a failure in its output or tests that are missing, makes it no pass.
func judge(first, second ran) (status, reason string) {
	switch failure := second.names.Failure(); {
	case !gaveResult(second):
		return machine.Stopped, ""
	case second.Code != 0:
		return machine.Failed, ""
	case failure != "":
		reason = "its output tells a failure: " + failure
	case second.tests() < 1:
		reason = "its output shows no test that ran (go test needs -v)"
	case second.tests() < first.tests():
		reason = fmt.Sprintf("it ran %s, the first run %d", teststep.Tests(second.tests()), first.tests())
	case second.skips > first.skips:
		reason = fmt.Sprintf("it skipped %s, the first run %d", teststep.Tests(second.skips), first.skips)
	default:
		return machine.Passed, ""
	}
	return machine.NotAccepted, reason
}

// tests is how many tests passed or failed.
func (r ran) tests() int { return r.done - r.skipped }

func notStarted(found ran) bool { return found.Code == notExecutable || found.Code == notFound }

// gaveResult says whether a command ran to an end of its own, a crash too.
func gaveResult(found ran) bool {
	return found.Code == 0 || found.Ended == command.Failed && !notStarted(found)
}

// timeLeft is what the second run may take: both together have the time of one command, and a run with a limit of its own
// keeps it. It is not enough when it is shorter than the first run was.
func (r Runner) timeLeft(ctx context.Context, first command.Outcome) (left time.Duration, enough bool) {
	took := first.Finished.Sub(first.Started)
	left = cmp.Or(r.limit, command.TimeLimit) - took
	if end, limited := ctx.Deadline(); limited {
		left = min(left, time.Until(end))
	}
	return left, ctx.Err() == nil && left >= took
}
