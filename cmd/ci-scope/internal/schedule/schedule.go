// Package schedule starts the checks of a run at once, but for those that wait for others, and the commands of one check
// in order.
package schedule

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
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
	// Machine gets a reading of the Mac at each failure; nil: none, and then no test step runs a second time.
	Machine *machine.Log
	limit   time.Duration // for both runs of a test step; 0: command.TimeLimit. Only a test sets it
	// Clean puts the checkout back to its commit, or says why it must not; nil: no test step runs a second time.
	Clean func(ctx context.Context) error
	// Plan makes the checks again, from what is on the disk after a clean; nil: they are the same.
	Plan func(ctx context.Context) ([]Check, error)
	ran  *history // set by Start; nil: a check runs alone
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
	r.ran = &history{checks: checks}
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
		if found.Status == result.Failed {
			r.Machine.Failed(ctx, id)
		}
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
	var unstable []string
	for at := range check.Commands {
		ended, note := r.command(ctx, stepOf{check, at, plan}, &tests)
		if ended.Code != 0 {
			gate := ""
			if ended.Code == 1 && checkspec.PrintsFindings(id) { // 2 is an error of the gate itself
				gate = id
			}
			failed := result.CheckResult(id, ended.Code, ended.Output, tests, gate)
			if note != "" {
				failed.Detail = machine.After(failed.Detail, note)
			}
			return failed
		}
		if note != "" {
			unstable = append(unstable, note)
		}
	}
	passed := result.CheckResult(id, 0, "", tests, "")
	if len(check.Spec.Steps) > 0 && tests.Done == 0 { // a pass that cannot show its tests must not look like one that can
		passed.Detail = result.CountUnknown
	}
	if steps := len(unstable); steps > 0 {
		if steps > 1 { // "2 steps unstable under load: " and the first: all would not reach the server
			unstable[0] = fmt.Sprintf("%d steps %s", steps, unstable[0])
		}
		passed.Detail = result.Fit(strings.TrimPrefix(passed.Detail+"; "+unstable[0], "; "), machine.DetailLimit)
	}
	return passed
}

// spec is the command at a place in a check.
func (r Runner) spec(check Check, at int) command.Spec {
	next := check.Commands[at]
	return command.Spec{
		Argv: next.Argv, Dir: r.Input.Root, Extra: next.Extra,
		Check: check.Spec.ID, Index: at + 1, Total: len(check.Commands),
		Scripts: r.Scripts, Activity: r.Activity, Announced: true,
	}
}

// hold waits until a heavy command may start.
func (r Runner) hold(ctx context.Context, check Check, at int) {
	if check.Commands[at].Heavy {
		r.Hold(ctx, check.Spec.ID, at+1)
	}
}

// command runs one command of a check, a failed test step maybe twice, and adds the tests it finished. note is what the
// check's detail says of the run that does not count.
func (r Runner) command(ctx context.Context, step stepOf, tests *result.TestCount) (ended command.Outcome, note string) {
	spec := r.spec(step.check, step.at)
	r.hold(ctx, step.check, step.at)
	command.Announce(spec)
	// Before a heavy command its listing was held too: it builds the same tests.
	if listed := step.plan.List(ctx, step.at, spec); listed.Status != "" {
		r.Timings.Add(timings.Listing, fmt.Sprintf("%s:%d", spec.Check, spec.Index), listed.Status, listed.Started, listed.Finished)
	}
	found := r.once(ctx, spec, step.plan, false)
	if found.Code != 0 && r.Machine != nil {
		found, note = r.failed(ctx, step, spec, found)
	}
	r.ran.add(spec.Check)
	add(tests, found.done, found.skipped, found.expected)
	return found.Outcome, note
}

// once runs a command; again: for the second time, in place of the first.
func (r Runner) once(ctx context.Context, spec command.Spec, plan *teststep.Plan, again bool) ran {
	begin := func() (*teststep.StepCounter, *command.Event) { return plan.Begin(spec.Index-1, spec.Dir) }
	if again {
		begin = func() (*teststep.StepCounter, *command.Event) { return plan.Again(spec.Dir) }
	}
	counter, begun := begin()
	if begun != nil {
		command.Send(spec, *begun)
	}
	spec.Line, spec.Tick = counter.Line, func() *command.Event { return counter.Tick(false) }
	ended := command.Run(ctx, spec)
	counter.Tick(true)
	if again {
		ended.Again = spec.Index
	}
	r.ended(spec.Check, spec.Index, ended)
	found := ran{Outcome: ended, expected: plan.End(ended.Code, counter), skips: counter.Skips(), names: counter.Names()}
	found.done, found.skipped = counter.Tests()
	return found
}

// ended tells of a command of a check that has ended.
func (r Runner) ended(check string, index int, ended command.Outcome) {
	if r.Ended != nil {
		r.Ended(check, ended)
	}
	r.Timings.Add(timings.Command, fmt.Sprintf("%s:%d", check, index), commandStatus(ended.Ended), ended.Started, ended.Finished)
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
