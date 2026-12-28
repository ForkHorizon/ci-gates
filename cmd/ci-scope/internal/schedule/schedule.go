// Package schedule starts the checks of a run at once, but for those that wait for others, and the commands of one check
// in order.
package schedule

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

// Runner is what the checks of a run share. They run at the same time, so none may change it.
type Runner struct {
	Gates    gate.Registry
	Input    gate.Input        // Activity is set for each gate
	Scripts  string            // see command.Spec
	Activity io.Writer         // gets whole lines from many goroutines; nil when nobody listens
	Timings  *timings.Recorder // gets every check, command and listing
	// Totals are the test counts of earlier runs, by Repository, owner/name.
	Totals     *teststep.Totals
	Repository string
	// Ended gets every command that has ended, those of one check in their order; nil: nobody wants them.
	Ended func(check string, ended command.Outcome)
	// Hold is called before each heavy command and returns when it may start.
	Hold func(ctx context.Context, check string, index int) (reason string, held time.Duration)
}

// Check is one check and its commands; a registered gate has none.
type Check struct {
	Spec     checkspec.Spec
	Commands []checkspec.Command
	After    []string // the checks that must have ended, passed or not; only those listed before this one count
}

// Start runs the checks, the fast and the full ones at once but for After, and returns when the last has ended. The
// results are in the order of the checks, whichever ended first.
func (r Runner) Start(ctx context.Context, checks []Check) []result.Result {
	results := make([]result.Result, len(checks))
	ended := make([]chan struct{}, len(checks))
	var all sync.WaitGroup
	for at, check := range checks {
		ended[at] = make(chan struct{})
		all.Go(func() {
			defer close(ended[at])
			for before, other := range checks[:at] {
				if slices.Contains(check.After, other.Spec.ID) {
					<-ended[before]
				}
			}
			results[at] = r.Run(ctx, check)
		})
	}
	all.Wait()
	return results
}

// Run gives the result of one check. A gate that panics fails: it must end neither the other checks nor this process,
// whose commands would run on.
func (r Runner) Run(ctx context.Context, check Check) (found result.Result) {
	id, in := check.Spec.ID, r.Input
	in.Ignore, in.MinLines = check.Spec.Ignore, check.Spec.MinLines
	started := r.Timings.Now()
	defer func() {
		if failure := recover(); failure != nil {
			found = result.Result{ID: id, Status: result.Failed, Detail: fmt.Sprintf("the gate crashed: %v", failure)}
		}
		r.Timings.Add(timings.Check, id, found.Status, started, r.Timings.Now())
		command.Emit(r.Activity, command.Event{Check: id, State: found.Status})
	}()
	in.Activity = func(reported map[string]any) {
		if event := command.GateEvent(id, reported); event != nil {
			command.Emit(r.Activity, event)
		}
	}
	if r.Gates.Has(id) { // a command tells itself that it starts
		command.Emit(r.Activity, command.Event{Check: id, State: "running"})
	}
	return r.Gates.Run(ctx, id, in, func(ctx context.Context) result.Result { return r.commands(ctx, check) })
}

// commands runs the commands of a check; the first that fails ends it.
func (r Runner) commands(ctx context.Context, check Check) result.Result {
	id := check.Spec.ID
	if skipped, nothing := checkspec.Skipped(id, check.Commands); nothing {
		return skipped
	}
	if len(check.Commands) == 0 { // it would pass without running anything
		return result.Result{ID: id, Status: result.Failed, Detail: "no command to run"}
	}
	plan, tests := teststep.NewPlan(r.Repository, check.Spec, check.Commands, r.Totals), result.TestCount{}
	for at := range check.Commands {
		ended := r.command(ctx, check, at, plan, &tests)
		if ended.Code != 0 {
			gate := ""
			if ended.Code == 1 && checkspec.PrintsFindings(id) { // 2 is an error of the gate itself
				gate = id
			}
			return result.CheckResult(id, ended.Code, ended.Output, tests, gate)
		}
	}
	passed := result.CheckResult(id, 0, "", tests, "")
	if len(check.Spec.Steps) > 0 && tests.Done == 0 { // a pass that cannot show its tests must not look like one that can
		passed.Detail = result.CountUnknown
	}
	return passed
}

// command runs one command of a check and adds the tests it finished.
func (r Runner) command(ctx context.Context, check Check, at int, plan *teststep.Plan, tests *result.TestCount) command.Outcome {
	id, next := check.Spec.ID, check.Commands[at]
	if next.Heavy {
		r.Hold(ctx, id, at+1)
	}
	spec := command.Spec{
		Argv: next.Argv, Dir: r.Input.Root, Extra: next.Extra,
		Check: id, Index: at + 1, Total: len(check.Commands),
		Scripts: r.Scripts, Activity: r.Activity, Announced: true,
	}
	command.Announce(spec)
	// Before a heavy command its listing was held too: it builds the same tests.
	if listed := plan.List(ctx, at, spec); listed.Status != "" {
		r.Timings.Add(timings.Listing, fmt.Sprintf("%s:%d", id, at+1), listed.Status, listed.Started, listed.Finished)
	}
	counter, begun := plan.Begin(at, r.Input.Root)
	if begun != nil {
		command.Send(spec, *begun)
	}
	spec.Line, spec.Tick = counter.Line, func() *command.Event { return counter.Tick(false) }
	ended := command.Run(ctx, spec)
	counter.Tick(true)
	r.Timings.Add(timings.Command, fmt.Sprintf("%s:%d", id, at+1), commandStatus(ended.Ended), ended.Started, ended.Finished)
	if r.Ended != nil {
		r.Ended(id, ended)
	}
	expected := plan.End(ended.Code, counter)
	done, skipped := counter.Tests()
	add(tests, done, skipped, expected)
	return ended
}

// add adds what one command counted.
func add(tests *result.TestCount, done, skipped, expected int) {
	tests.Done, tests.Skipped = tests.Done+done, tests.Skipped+skipped // skips alone too: a unittest class may tell only those
	if done > 0 {
		tests.Expected += max(done, expected)
	}
}

// commandStatus is how a command ended, as its timing entry says it.
func commandStatus(ended string) string {
	switch ended {
	case command.OK:
		return timings.OK
	case command.KilledSize, command.KilledTime:
		return "killed"
	}
	return "failed"
}
