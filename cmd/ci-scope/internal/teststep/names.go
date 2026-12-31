// What the output of a run says of its tests beside their count: which failed, with what message, and how many did not run.
package teststep

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Names is what one run printed of its tests, subtests and the tests inside a suite too.
type Names struct {
	failed  []string // as they came
	skipped int
	broken  string            // a line that tells a failure without a name
	said    map[string]string // the first message of a test

	current  string // the test whose messages follow
	await    bool   // the next line is its message
	previous string // the line before
}

// Failed says whether the output names a test that failed.
func (n *Names) Failed() bool { return len(n.failed) > 0 }

// Failure is a test that failed, or a line that tells a failure; "" when the output has neither.
func (n *Names) Failure() string {
	if n.Failed() {
		return n.failed[0]
	}
	return n.broken
}

// Short names the tests that failed, each with its first message, in at most limit bytes.
func (n *Names) Short(limit int) string {
	const most = 2
	shown := slices.DeleteFunc(slices.Clone(n.failed), func(name string) bool { return n.said[name] == "" })
	if len(shown) == 0 { // a suite fails with its tests, and has nothing to say of its own
		shown = n.failed
	}
	rest := ""
	if more := len(shown) - most; more > 0 {
		shown, rest = shown[:most], fmt.Sprintf(", +%d more", more)
	}
	var texts []string
	for _, name := range shown {
		text := name
		if said := n.said[name]; said != "" {
			text = result.Fit(name, limit/len(shown)*2/3) + ": " + said
		}
		texts = append(texts, result.Fit(text, (limit-len(rest))/len(shown)-1))
	}
	return strings.Join(texts, ", ") + rest
}

// Tests is a number of tests in words.
func Tests(count int) string {
	if count == 1 {
		return "1 test"
	}
	return fmt.Sprintf("%d tests", count)
}

// failures are the words for a test that failed, passes those for one that passed. Any other is a skip.
var (
	failures = []string{"FAIL", "FAILED", "ERROR", "failed", "✖", "✘", "not ok"}
	passes   = []string{"PASS", "PASSED", "ok", "passed", "✔"}
)

// Every pattern has the groups "as" (one of those words) and "name". The first that matches has the line.
var namedLines = []*regexp.Regexp{
	regexp.MustCompile(`^\s*--- (?P<as>PASS|FAIL|SKIP): (?P<name>\S+)`),                                         // go
	regexp.MustCompile(`^test (?P<name>\S.*?)(?: - should panic)? \.\.\. (?P<as>ok|FAILED|ignored)\b`),          // cargo
	regexp.MustCompile(`^(?P<as>FAILED|ERROR) (?P<name>\S.*?\.py::.+)$`),                                        // pytest
	regexp.MustCompile(`^(?P<as>FAIL|ERROR): (?P<name>\S+ \([\w.<>]+\))`),                                       // unittest
	regexp.MustCompile(`^Test [Cc]ase '(?P<name>.+?)' (?P<as>passed|failed|skipped)`),                           // xcodebuild
	regexp.MustCompile(`^(?P<as>[✔✘➜━]) Test (?P<name>.+?)(?: with \d+ test cases?)? (?:passed|failed) after `), // swift: a name may say "passed"
	regexp.MustCompile(`^(?P<as>➜) Test (?P<name>.+) skipped`),
	regexp.MustCompile(`^\s*(?P<as>[✔✖﹣⚠]) (?P<name>.+) \(\d[\d.]*ms\)(?P<skip> # .*)?$`),           // node
	regexp.MustCompile(`^\s*(?P<as>not ok|ok) \d+ - (?P<name>.+?)(?P<skip> # (?:SKIP|TODO)\b.*)?$`), // tap
	regexp.MustCompile(`^\s*(?P<as>FAIL)  +(?P<name>\S.* > .+?)$`),                                  // vitest
	regexp.MustCompile(`^(?P<name>\S.* > .+) (?P<as>PASSED|FAILED|SKIPPED)$`),                       // gradle
}

var (
	// The lines that tell a failure without the name of a test. A line of a log may match: then a second run is refused that
	// was good, never the other way round.
	broken = regexp.MustCompile(`^FAIL(?:\s|$)|^\s+FAIL  |^panic: |^fatal error: |^test result: FAILED|^FAILED \(|SUBFAIL|` +
		`^ERROR \S+\.py\b|^[= ]*(?:\d+ [a-z ]+, )*[1-9]\d* (?:failed|errors?)\b.* in \d|^\s*Test(?:s| Files):?\s+(?:.*\s)?[1-9]\d* failed|` +
		`^[ℹ#] (?:fail|cancelled) [1-9]|^✘ |^Test Suite '.*' failed|^\*\* TEST FAILED|^BUILD FAILED|^FAILURE: `)

	skippedCount = regexp.MustCompile(`^(?:OK|FAILED) \(.*\bskipped=(\d+)`) // unittest, its subtests too
	goRuns       = regexp.MustCompile(`^=== (?:RUN|CONT|NAME)\s+(\S+)$`)
	goSaid       = regexp.MustCompile(`^\s+[^\s:]+\.go:\d+: (.*\S)`)
	cargoSaid    = regexp.MustCompile(`^---- (.+?)(?: - should panic)? stdout ----$`)
	xcodeSaid    = regexp.MustCompile(`: error: (\S.*?) : (.*\S)`)
	swiftSaid    = regexp.MustCompile(`^✘ Test (.+?) recorded an issue.*? at \S+?:\d+:\d+: (.*\S)`)
	tapSaid      = regexp.MustCompile(`^\s+error: ['"]?([^|].*?)['"]?$`)
	notSaid      = regexp.MustCompile(`^(?:\s*$|thread '.*' (?:\(\d+\) )?panicked at .*:$|note: |  File |    |\d+ subtests? failed)`)
)

// line reads one line of a run without its colors.
func (n *Names) line(line string) {
	recap := strings.HasPrefix(n.previous, "test at ")
	n.previous = line
	if n.result(line, recap) {
		return
	}
	if found := skippedCount.FindStringSubmatch(line); found != nil {
		n.skipped += number(found[1])
	}
	if n.broken == "" && broken.MatchString(line) {
		n.broken = result.Strip(line)
	}
	n.message(line)
}

// result reads a line that has the result of a test. recap: node repeats at its end the tests that failed, with what they
// said.
func (n *Names) result(line string, recap bool) bool {
	for _, pattern := range namedLines {
		found := pattern.FindStringSubmatch(line)
		if found == nil {
			continue
		}
		as, name := found[pattern.SubexpIndex("as")], found[pattern.SubexpIndex("name")]
		skip := pattern.SubexpIndex("skip")
		n.current, n.await = "", false
		switch {
		case strings.HasPrefix(name, "run with "): // the summary of a swift run
			continue
		case recap && skip >= 0:
			n.current, n.await = name, true
		case skip >= 0 && found[skip] != "":
			n.skipped++
		case slices.Contains(failures, as):
			n.fail(name)
		case !slices.Contains(passes, as):
			n.skipped++
		}
		return true
	}
	return false
}

func (n *Names) fail(name string) {
	said := ""
	if strings.Contains(name, ".py::") {
		name, said = idAndReason(name)
	}
	if !slices.Contains(n.failed, name) {
		n.failed = append(n.failed, name)
	}
	n.tell(name, said)
	n.current, n.await = name, strings.Contains(name, " > ") // vitest: its next line is the message
}

// idAndReason divides pytest's "a.py::test_a[b - c] - message".
func idAndReason(text string) (id, reason string) {
	from := 0
	if open, dash := strings.Index(text, "["), strings.Index(text, " - "); open >= 0 && open < dash {
		if from = strings.Index(text, "] - "); from < 0 {
			return text, ""
		}
	}
	id, reason, _ = strings.Cut(text[from:], " - ")
	return text[:from] + id, reason
}

// tell keeps the first message of a test.
func (n *Names) tell(name, said string) {
	if n.said[name] == "" && said != "" {
		n.said[name] = result.Clip(said, maxSummary)
	}
}

// message reads a line that may be what a test said.
func (n *Names) message(line string) {
	if found := goRuns.FindStringSubmatch(line); found != nil {
		n.current, n.await = found[1], false
		return
	}
	if found := cargoSaid.FindStringSubmatch(line); found != nil {
		n.current, n.await = found[1], true
		return
	}
	for _, pattern := range []*regexp.Regexp{xcodeSaid, swiftSaid} {
		if found := pattern.FindStringSubmatch(line); found != nil {
			n.tell(found[1], found[2])
			return
		}
	}
	if n.current == "" {
		return
	}
	if strings.HasPrefix(line, "Traceback ") { // unittest, after the docstring of the test
		n.await = true
	} else if found := goSaid.FindStringSubmatch(line); found != nil {
		n.tell(n.current, found[1])
	} else if strings.HasPrefix(line, "panic: ") {
		n.tell(n.current, line)
	} else if found := tapSaid.FindStringSubmatch(line); found != nil && !notSaid.MatchString(found[1]) {
		n.tell(n.current, found[1])
	} else if n.await && !notSaid.MatchString(line) {
		n.tell(n.current, result.Strip(line))
		n.await = false
	}
}
