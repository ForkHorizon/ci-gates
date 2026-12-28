// A check's commands as steps, and the count of tests that each is expected to run and ran.
package teststep

import (
	"fmt"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

const testsLane = "tests"

// step is one command of a check.
type step struct {
	name, runner string
	total        *int // listed, else remembered; nil: unknown
	listed       bool // total is exact: the runner told it, or the step has ended
	whole        bool // the command is its runner alone, so the total it announces is the step's
}

// Plan counts the tests of one check. It belongs to that check alone, so checks that run at the same time share nothing.
type Plan struct {
	repository, lane string
	totals           *Totals
	steps            []step
	at               int // the step that runs
	expected         int // what its runner had listed before it began; a total it announces itself is no promise
	done             int // tests counted by the steps that have ended
	listing          bool
}

// NewPlan makes a plan in which every step starts with its remembered count: of the tests lane its typed steps, of every
// other check one step per command, named by the command.
func NewPlan(repository string, spec checkspec.Spec, commands []checkspec.Command, totals *Totals) *Plan {
	p := &Plan{repository: repository, lane: spec.ID, totals: totals}
	if spec.ID == "project-tests" {
		p.lane = testsLane
	}
	for at, next := range commands {
		one := step{runner: "other"}
		if p.lane == testsLane && len(spec.Steps) == len(commands) {
			one.name, one.runner = spec.Steps[at].Name, spec.Steps[at].Runner
		} else if one.name = command.Label(next.Argv); len(commands) > 1 {
			one.name = fmt.Sprintf("%s %d/%d", one.name, at+1, len(commands))
		}
		one.whole = wholeStep(pytest, shellText(next.Argv))
		one.total = totals.Count(StepKey(repository, p.lane, one.name))
		p.steps = append(p.steps, one)
	}
	return p
}

// Begin starts a step and gives its counter and the event that shows the whole count so far, nil for a check whose job
// is not to run tests.
func (p *Plan) Begin(at int, root string) (*StepCounter, *command.Event) {
	p.at, p.expected = at, 0
	if one := p.steps[at]; one.listed && one.total != nil {
		p.expected = *one.total
	}
	counter := newStepCounter(p, root)
	if p.lane != testsLane {
		return counter, nil
	}
	return counter, counter.tests("", 0)
}

// End ends the step that runs, whose command ended with this exit code, and gives how many tests its runner had listed. A
// run that never really ran (126, 127: not runnable; a signal or a limit killed it) is not remembered; a red run may have
// stopped early, so it only raises the count; a green run that counted nothing (gradle up to date, a runner that prints no
// count) keeps it. For the rest of the check the step's total is what it counted.
func (p *Plan) End(code int, counter *StepCounter) int {
	one := &p.steps[p.at]
	done := counter.done
	if one.runner == vitest { // `vitest list` leaves skipped tests out
		done = max(0, done-counter.skipped)
	}
	p.done += done
	one.total, one.listed = new(done), true
	key, before := StepKey(p.repository, p.lane, one.name), 0
	if known := p.totals.Count(key); known != nil {
		before = *known
	}
	if 0 <= code && code < 126 && (done > before || code == 0 && (done > 0 || before == 0)) {
		p.totals.Remember(key, done)
	}
	return p.expected
}

// total is that of the whole check, nil while that of a step is unknown.
func (p *Plan) total() *int {
	sum := 0
	for _, one := range p.steps {
		if one.total == nil {
			return nil
		}
		sum += *one.total
	}
	return &sum
}

// approximate says that part of the total is remembered, not listed. A remembered 0, of a step without tests, is no doubt.
func (p *Plan) approximate() bool {
	for _, one := range p.steps {
		if one.total != nil && *one.total > 0 && !one.listed {
			return true
		}
	}
	return false
}

// adopt takes the total that pytest's plugin announced for the running step: as good as a listing.
func (p *Plan) adopt(total int) {
	if one := &p.steps[p.at]; one.whole {
		one.total, one.listed = &total, true
	}
}

// place is the step of a marker's event: what the marker says is then its detail.
func (p *Plan) place() string {
	if p.listing && p.lane == testsLane { // the build bar of a listing stays a build
		return ""
	}
	if p.lane == testsLane || len(p.steps) > 1 {
		return p.steps[p.at].name
	}
	return ""
}
