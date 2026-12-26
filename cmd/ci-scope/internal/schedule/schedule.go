// Package schedule starts the checks of a run all at once, and the commands of one check in order.
package schedule

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Runner is what the checks of a run share. They run at the same time, so none may change it.
type Runner struct {
	Gates    gate.Registry
	Input    gate.Input // Activity is set for each gate
	Scripts  string     // see command.Spec
	Activity io.Writer  // gets whole lines from many goroutines; nil when nobody listens
	// Hold is called before each heavy command and returns when it may start.
	Hold func(ctx context.Context, check string, index int) (reason string, held time.Duration)
}

// Check is one check and its commands; a registered gate has none.
type Check struct {
	Spec     checkspec.Spec
	Commands []checkspec.Command
}

// Start runs the checks, the fast and the full ones at once, and returns when the last has ended. The results are in the
// order of the checks, whichever ended first.
func (r Runner) Start(ctx context.Context, checks []Check) []result.Result {
	results := make([]result.Result, len(checks))
	var all sync.WaitGroup
	for at, check := range checks {
		all.Go(func() { results[at] = r.Run(ctx, check) })
	}
	all.Wait()
	return results
}

// Run gives the result of one check. A gate that panics fails: it must end neither the other checks nor this process,
// whose commands would run on.
func (r Runner) Run(ctx context.Context, check Check) (found result.Result) {
	id, in := check.Spec.ID, r.Input
	defer func() {
		if failure := recover(); failure != nil {
			found = result.Result{ID: id, Status: result.Failed, Detail: fmt.Sprintf("the gate crashed: %v", failure)}
		}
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
	id, total := check.Spec.ID, len(check.Commands)
	if skipped, nothing := checkspec.Skipped(id, check.Commands); nothing {
		return skipped
	}
	if total == 0 { // it would pass without running anything
		return result.Result{ID: id, Status: result.Failed, Detail: "no command to run"}
	}
	for at, next := range check.Commands {
		if next.Heavy {
			r.Hold(ctx, id, at+1)
		}
		ended := command.Run(ctx, command.Spec{
			Argv: next.Argv, Dir: r.Input.Root, Extra: next.Extra,
			Check: id, Index: at + 1, Total: total,
			Scripts: r.Scripts, Activity: r.Activity,
		})
		if ended.Code != 0 {
			gate := ""
			if ended.Code == 1 && checkspec.PrintsFindings(id) { // 2 is an error of the script itself
				gate = id
			}
			return result.CheckResult(id, ended.Code, ended.Output, result.TestCount{}, gate)
		}
	}
	passed := result.CheckResult(id, 0, "", result.TestCount{}, "")
	if len(check.Spec.Steps) > 0 { // tests are counted from task 257 on; a pass that cannot show its tests says so
		passed.Detail = result.CountUnknown
	}
	return passed
}
