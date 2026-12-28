// The finished tests of one command's output, for any project's test run.
package teststep

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var cargoBinary = result.Pattern(`^{s}+(?:Running (?:unittests )?({S}+)|Doc-tests ({S}+))`)

// Counter counts the tests that finish in the output of one command.
type Counter struct {
	tally         // skipped: finished without running (ignored, skipped, todo)
	total  int    // of the whole run, known before its first test ends; 0: unknown
	runner string // that printed the last test

	binary   string // the cargo test binary that is running
	previous string // the line before

	// An open node suite: whether the results at each depth were all skipped, for the depths that are not yet folded into
	// their parent. They grow towards the end.
	open  bool
	suite []depth
}

type depth struct {
	indent  int
	skipped bool
}

// Line reads one line and gives the event of a finished test or a compiler, else nil.
func (c *Counter) Line(line string) *command.Event {
	if binary := cargoBinary.FindStringSubmatch(line); binary != nil {
		c.binary = "doc-tests " + binary[2]
		if binary[1] != "" {
			c.binary = command.BaseName(binary[1])
		}
		return nil
	}
	if compiled := command.Compiling(line); compiled != nil {
		return compiled
	}
	runner, found := summary(line)
	if runner == "" {
		if runner, found.done = runnerOf(line), 1; runner != "" && skips(line) {
			found.skipped = 1
		}
	}
	// node's closing "failing tests:" list repeats each failure under a "test at <file>:<line>" line.
	recap := strings.HasPrefix(c.previous, "test at ")
	c.previous = line
	c.trackSuite(line)
	if runner == "" || runner == node && recap {
		return nil
	}
	if runner == node { // a suite whose inner tests were all skipped passed nothing
		if c.allSkipped(0) {
			found.skipped = 1
		}
		c.open, c.suite = false, nil
	}
	c.done, c.skipped, c.runner = c.done+found.done, c.skipped+found.skipped, runner
	if runner == pytest { // its plugin reports live, with pytest's own total: no second one
		return nil
	}
	event := &command.Event{Step: runner, Current: new(c.done)}
	if runner == cargo {
		event.Detail = c.binary
	}
	if c.total >= c.done { // a total below the count would be a lie; the count is shown alone
		event.Total = new(c.total)
	}
	return event
}

// trackSuite keeps the indented results of an open node suite (spec `▶ name`, tap `# Subtest: name`). node's closing
// summary and failure list close it, so an error text there never decides how a test counts; what a test prints at
// column 0 (a log line, a warning) does not.
func (c *Counter) trackSuite(line string) {
	inner := result.Strip(line)
	first, _ := utf8.DecodeRuneInString(line)
	switch {
	case line != "" && result.IsSpace(first) && runnerOf(inner) == node: // a test inside a suite, not counted itself
		// tap indents only the results of subtests; a line of the spec reporter counts only inside an opened suite
		if c.open || strings.HasPrefix(inner, "ok ") || strings.HasPrefix(inner, "not ok ") {
			c.open = true
			c.nest(line)
		}
	case strings.HasPrefix(line, "▶ "), strings.HasPrefix(line, "# Subtest: "):
		c.open, c.suite = true, nil
	case strings.HasPrefix(line, "ℹ "), strings.HasPrefix(line, "✖ failing tests:"), strings.HasPrefix(line, "test at "):
		c.open, c.suite = false, nil
	}
}

// nest keeps one entry per depth, not one per result: a large suite stays cheap.
func (c *Counter) nest(line string) {
	indent := utf8.RuneCountInString(line) - utf8.RuneCountInString(strings.TrimLeftFunc(line, result.IsSpace))
	skipped := c.allSkipped(indent) || skips(result.Strip(line)) // a nested suite closes after its tests
	if last := len(c.suite) - 1; last >= 0 && c.suite[last].indent == indent {
		skipped = c.suite[last].skipped && skipped
		c.suite = c.suite[:last]
	}
	c.suite = append(c.suite, depth{indent, skipped})
}

// allSkipped says whether the results nested deeper than indent were all skipped, and folds them into the line that closes
// them, so a later test at that depth is judged on its own. ponytail: the spec reporter prints a test with subtests like
// a suite, so one whose subtests were all skipped reads as skipped too, though its body ran: never more passed.
func (c *Counter) allSkipped(indent int) bool {
	at := len(c.suite)
	for at > 0 && c.suite[at-1].indent > indent {
		at--
	}
	inner := c.suite[at:]
	c.suite = c.suite[:at]
	return len(inner) > 0 && !slices.ContainsFunc(inner, func(one depth) bool { return !one.skipped })
}
