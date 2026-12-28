// What test runners print about their tests: one line per finished test, or the summary that closes a run.
package teststep

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// The runners that the counting treats in a way of their own.
const (
	cargo    = "cargo test"
	unittest = "unittest"
	node     = "node test"
	vitest   = "vitest"
	pytest   = "pytest"
	gradle   = "gradle"
)

const (
	maxSummary = 400           // characters; no summary is longer, and a longer line would only cost time
	maxCount   = 1_000_000_000 // a larger number that a test prints is read as this one
)

// finished has one finished test per matching line. The order counts: the first runner that matches has the line.
var finished = []struct {
	runner  string
	pattern *regexp.Regexp
}{
	{cargo, result.Pattern(`^test {S}.* \.\.\. (?:ok|FAILED|ignored){>}`)},
	{"go test", result.Pattern(`^--- (?:PASS|FAIL|SKIP): `)}, // indented lines are subtests
	{unittest, result.Pattern(`^{S}.* \.\.\. (?:ok|FAIL|ERROR|skipped{>}|expected failure|unexpected success)`)},
	{"xcodebuild", result.Pattern(`^Test [Cc]ase '.*' (?:passed|failed|skipped)`)},
	{"swift test", result.Pattern(`^[✔✘━] Test .* (?:passed|failed) after |^➜ Test .* skipped`)}, // see swiftRun
	{node, result.Pattern(`^(?:ok|not ok) {d}+ - |^[✔✖﹣⚠] .* \({d}[{d}.]*ms\)`)},                 // not eslint's "✖ 2 problems (0"
}

// swiftRun begins the summary of a swift run, which is no test.
var swiftRun = result.Pattern(`^[✔✘━] Test run with `)

// Of the finished tests, those that did not run or whose result does not count: Rust #[ignore], go t.Skip, unittest skips
// and expected failures, XCTSkip, swift disabled tests and known issues, node skip and todo (its spec reporter puts
// "# SKIP", "# TODO" or the reason after the duration).
var (
	skippedLine = result.Pattern(`^--- SKIP: |^Test [Cc]ase '.*' skipped|^[➜━] Test |^(?:not )?ok {d}+ - .* # (?:SKIP|TODO){>}|^[﹣⚠] |^[✔✖] .* \({d}[{d}.]*ms\) # `)
	skippedWord = regexp.MustCompile(` \.\.\. (?:ignored|skipped|expected failure)`)
	wordFirst   = result.Pattern(`^{w}`)
	ranEndings  = []string{" ... ok", " ... FAILED", " ... FAIL", " ... ERROR"}
)

// runnerOf is the runner whose finished test the line reports, or "".
func runnerOf(line string) string {
	for _, one := range finished {
		if one.pattern.MatchString(line) && !(one.runner == "swift test" && swiftRun.MatchString(line)) {
			return one.runner
		}
	}
	return ""
}

// skips says whether the finished test of the line did not run.
func skips(line string) bool {
	if skippedLine.MatchString(line) {
		return true
	}
	// A line that ends in a result (a docstring said "... ignored") is no skip.
	if slices.ContainsFunc(ranEndings, func(ending string) bool { return strings.HasSuffix(line, ending) }) {
		return false
	}
	return slices.ContainsFunc(skippedWord.FindAllStringIndex(line, -1), func(at []int) bool {
		return !wordFirst.MatchString(line[at[1]:])
	})
}

// Runners counted from the summary that closes their run, because they print no line per test when their output is not a
// terminal: "Tests  5 failed | 9 passed | 2 skipped (16)" and "== 2 passed, 1 skipped in 0.01s ==".
var (
	vitestSummary = result.Pattern(`^Tests{s}+({d}+ {w}.*)\(({d}+)\)$`)
	pytestSummary = result.Pattern(`^({d}+ [a-z]+[a-z, {d}]*) in {d}[{d}.]*s(?: \([{d}:]+\))?$`)
	summaryPart   = result.Pattern(`({d}+) ([a-z]+(?: [a-z]+)*)`)
	color         = result.Pattern(`\x1b\[[0-9;]*m`)
)

// tally is how many tests finished, and how many of them were skipped.
type tally struct{ done, skipped int }

// summary is the runner and the tests of a line that closes a vitest or pytest run; else the runner is "".
func summary(line string) (runner string, found tally) {
	plain := strings.Trim(uncolored(line), "= \t") // pytest pads its summary to the terminal's width
	if utf8.RuneCountInString(plain) > maxSummary {
		return "", tally{}
	}
	if match := vitestSummary.FindStringSubmatch(plain); match != nil {
		ran, all := 0, number(match[2])
		for _, part := range summaryPart.FindAllStringSubmatch(match[1], -1) {
			if part[2] == "passed" || part[2] == "failed" { // whatever is neither did not run
				ran += number(part[1])
			}
		}
		return vitest, tally{all, max(0, all-ran)}
	}
	match := pytestSummary.FindStringSubmatch(plain)
	if match == nil {
		return "", tally{}
	}
	counts := map[string]int{}
	for _, part := range summaryPart.FindAllStringSubmatch(match[1], -1) {
		counts[part[2]] = number(part[1])
	}
	skipped := counts["skipped"] + counts["xfailed"]
	return pytest, tally{skipped + counts["passed"] + counts["failed"] + counts["xpassed"], skipped}
}

func uncolored(line string) string {
	if !strings.Contains(line, "\x1b") {
		return line
	}
	return color.ReplaceAllString(line, "")
}

// number reads decimal digits of any script, as Python's int.
func number(digits string) int {
	value, err := strconv.Atoi(result.ASCIIDigits(digits))
	if err != nil {
		return maxCount
	}
	return min(value, maxCount)
}
