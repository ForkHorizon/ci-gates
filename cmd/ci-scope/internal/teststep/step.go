// The live count of one step of a check, worded for the agent against the whole check's total: "tests 120/458" with the
// step and its runner as detail. A compiler's bar reads "build 220/222", never like a test count. The step's typed runner
// adds what the plain counter cannot know: vitest's lines per file, unittest's closing "Ran N tests", gradle's lines and
// reports.
package teststep

import (
	"fmt"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var (
	// vitest without a terminal: " ✓ a.test.ts (12 tests | 2 skipped) 30ms", " ❯ b.test.ts (3 tests | 1 failed)"
	vitestFile      = result.Pattern(`^{s}*[✓❯×↓] {S}.*? \(({d}{1,9}) tests?((?: \| {d}+ {w}+)*)\)`)
	vitestSkipped   = result.Pattern(`({d}+) (?:skipped|todo){>}`)
	unittestRan     = result.Pattern(`^Ran ({d}+) tests? in `)
	unittestSkipped = result.Pattern(`^(?:OK|FAILED) \((?:.*[^{W}])?skipped=({d}+)`)
	gradleLine      = result.Pattern(`^{S}.* > .+ (PASSED|FAILED|SKIPPED)$`) // testLogging's lines per test
)

// StepCounter counts the running step of a plan on top of the tests its earlier steps counted. Its methods are for one
// goroutine at a time; Line and Tick are the hooks of command.Spec.
type StepCounter struct {
	Counter
	plan  *Plan
	root  string
	label string // the step's name
	typed string // the step's runner

	files        tally // vitest: counted from lines per file, until its summary replaces them
	verbose, ran bool  // unittest: printed a line per test; counted from "Ran N tests"
	lines        tally // gradle
	started      time.Time
	looked       time.Time // at gradle's reports
	session      *session  // pytest's own count
	shown        int       // the highest count of this step so far
	names        *Names
}

// session is a run of pytest inside the step: the count before it, and its own.
type session struct{ before, current int }

func newStepCounter(plan *Plan, root string) *StepCounter {
	one := plan.steps[plan.at]
	return &StepCounter{plan: plan, root: root, label: one.name, typed: one.runner, started: time.Now(), names: &Names{said: map[string]string{}}}
}

// Tests is how many tests finished, and how many of those were skipped.
func (c *StepCounter) Tests() (done, skipped int) { return c.done, c.skipped }

// Skips is how many tests did not run, subtests and inner tests too when the runner prints them: the count leaves those out.
func (c *StepCounter) Skips() int { return max(c.skipped, c.names.skipped) }

// Names is what the output said of single tests.
func (c *StepCounter) Names() *Names { return c.names }

// Line reads one line of the step's output.
func (c *StepCounter) Line(line string) *command.Event {
	if marked := command.Marker(line); marked != nil {
		return c.marker(marked)
	}
	c.names.line(uncolored(line))
	if built := command.Compiling(line); built != nil {
		built.Step, built.Detail = "build", joined(c.label, built.Detail)
		return built
	}
	handled, event := false, (*command.Event)(nil)
	switch c.typed {
	case vitest:
		handled, event = c.vitest(line)
	case unittest:
		handled, event = c.unittest(line)
	case gradle:
		handled, event = c.gradleLine(line)
	}
	if handled {
		return event
	}
	if event = c.Counter.Line(line); event == nil {
		return nil
	}
	return c.tests(event.Detail, c.done)
}

// marker rewrites a marker for the running step: anything may print one.
func (c *StepCounter) marker(marked *command.Event) *command.Event {
	if marked.Step == pytest && marked.Current != nil { // its plugin's own n of total, for its own session
		current := *marked.Current
		if c.session == nil || current < c.session.current { // a new session starts on what the step counted
			c.session = &session{before: max(c.done, c.shown)}
		}
		c.session.current = current
		if marked.Total != nil && c.session.before == 0 { // of the step's first session
			c.plan.adopt(*marked.Total)
		}
		return c.tests("", c.session.before+current)
	}
	if place := c.plan.place(); place != "" {
		marked.Step, marked.Detail = place, joined(marked.Step, marked.Detail)
	}
	return marked
}

func (c *StepCounter) vitest(line string) (bool, *command.Event) {
	if found := vitestFile.FindStringSubmatch(uncolored(line)); found != nil {
		file := tally{done: number(found[1])}
		for _, part := range vitestSkipped.FindAllStringSubmatch(found[2], -1) {
			file.skipped += number(part[1])
		}
		c.done, c.skipped, c.runner = c.done+file.done, c.skipped+file.skipped, vitest
		c.files = tally{c.files.done + file.done, c.files.skipped + file.skipped}
		return true, c.tests("", c.done)
	}
	if runner, _ := summary(line); runner == vitest { // it counts every file again: it replaces them
		c.done, c.skipped, c.files = c.done-c.files.done, c.skipped-c.files.skipped, tally{}
	}
	return false, nil
}

func (c *StepCounter) unittest(line string) (bool, *command.Event) {
	c.verbose = c.verbose || runnerOf(line) == unittest
	if ran := unittestRan.FindStringSubmatch(line); ran != nil && !c.verbose { // without -v its closing count is all
		c.done, c.ran, c.runner = c.done+number(ran[1]), true, unittest
		return true, c.tests("", c.done)
	}
	if skips := unittestSkipped.FindStringSubmatch(line); skips != nil && c.ran {
		c.skipped += number(skips[1])
		return true, nil
	}
	return false, nil
}

// tests is the event of this many tests of the step. A total below the count would be a lie; the count is shown alone.
func (c *StepCounter) tests(detail string, own int) *command.Event {
	if c.typed == vitest {
		own -= c.skipped // `vitest list` leaves skipped tests out, so a vitest step counts those that ran
	}
	c.shown = max(c.shown, own)
	count, whole := c.plan.done+own, c.plan.total()
	event := &command.Event{Step: "tests"}
	if own <= 0 && count > 0 { // a later step that counted nothing yet: no count that looks stalled, no reset to 0
		soFar := fmt.Sprint(count)
		if whole != nil && *whole > 0 {
			about := ""
			if c.plan.approximate() {
				about = "≈"
			}
			soFar = fmt.Sprintf("%d/%s%d", count, about, *whole)
		}
		detail = joined(soFar+" so far", detail)
	} else if whole != nil && *whole >= count {
		event.Total, event.Approx = whole, c.plan.approximate()
	}
	if own > 0 {
		event.Current = &count
	}
	runner := c.typed
	if runner == "other" || runner == c.label {
		runner = c.runner
	}
	if runner == c.label {
		runner = ""
	}
	event.Detail = joined(c.label, runner, detail)
	return event
}

// joined puts " · " between the parts that are not empty.
func joined(parts ...string) string {
	var shown []string
	for _, part := range parts {
		if part != "" {
			shown = append(shown, part)
		}
	}
	return strings.Join(shown, " · ")
}
