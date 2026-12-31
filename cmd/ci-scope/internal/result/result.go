// Package result owns the result item of one check, the verdict line and JSON line of a run, and its exit code.
package result

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The states of a check.
const (
	Passed  = "passed"
	Failed  = "failed"
	Skipped = "skipped"
)

const (
	maxDetail    = 160
	maxRawDetail = 4_000
	// MaxOutput is how many characters of a command's output, counted from its end, a result is made of.
	MaxOutput = 16_000
	// protectedHint tells the author what clears a failure that only the owner can approve.
	protectedHint = " | Protected files need the owner's approval: push the branch and open a PR, then approve it in the CI Scope Inbox."
)

// CountUnknown is the detail of a passed test check whose output showed no test.
const CountUnknown = "test count unknown: no test result was recognised in the output"

// Result is the outcome of one check. JSONLine prints it; the tags are for reading that line.
type Result struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	// Unstructured: no known format matched, and Excerpt holds the cleaned output for an optional model step on the
	// agent. The excerpt never leaves the agent's machine.
	Unstructured bool   `json:"unstructured,omitempty"`
	Excerpt      string `json:"excerpt,omitempty"`
	Deferred     bool   `json:"deferred,omitempty"` // the pull request check blocks it, a local hook must not
}

// TestCount is the tests of one check: Done finished (skipped ones too), Expected were listed by the runner.
type TestCount struct{ Done, Expected, Skipped int }

// Clip puts a text on one line of at most limit characters.
func Clip(text string, limit int) string {
	flat := flatten(text)
	if utf8.RuneCountInString(flat) <= limit {
		return flat
	}
	// The cause of a failed command is at the end of its output, so keep the tail and only a short head.
	start := limit / 4
	return head(flat, start) + cut + tail(flat, limit-start-1)
}

// Fit is the head of a text, on one line, that fits into so many bytes: the agent counts bytes.
func Fit(text string, limit int) string {
	flat := flatten(text)
	if len(flat) <= limit {
		return flat
	}
	end := 0
	for at, letter := range flat {
		if at+utf8.RuneLen(letter) > limit-len(cut) {
			break
		}
		end = at + utf8.RuneLen(letter)
	}
	return flat[:end] + cut
}

// VerdictLine is the one line a run prints.
func VerdictLine(results []Result) string {
	var shown []string
	failed, hint := 0, ""
	for _, item := range results {
		// A skipped check did not run: the server fails it when required, so it is not a pass here either.
		if item.Status == Passed {
			continue
		}
		failed++
		if item.ID == "protected-files" || item.Deferred {
			hint = protectedHint
		}
		if failed <= maxFindings {
			detail := item.Detail
			if detail == "" {
				detail = "failed"
			}
			shown = append(shown, item.ID+": "+Clip(detail, maxDetail))
		}
	}
	if failed > 0 {
		more := ""
		if failed > maxFindings {
			more = fmt.Sprintf(" (+%d more)", failed-maxFindings)
		}
		return "CI Scope: FAILED — " + strings.Join(shown, "; ") + more + hint
	}
	if len(results) == 0 {
		return "CI Scope: FAILED — no check produced a result"
	}
	return fmt.Sprintf("CI Scope: PASSED — %d of %d checks passed", len(results), len(results))
}

// TestsPassed says how many tests a passing check passed and skipped, and how many fewer finished than its runner
// listed (a bare command outside a check: than its last passing run).
func TestsPassed(tests TestCount) string {
	if tests.Done == 0 {
		return ""
	}
	passed, fewer := strconv.Itoa(tests.Done-tests.Skipped), ""
	if tests.Done < tests.Expected {
		passed += fmt.Sprintf(" of %d", tests.Expected)
		fewer = fmt.Sprintf(": %d fewer than expected", tests.Expected-tests.Done)
	}
	if tests.Skipped != 0 {
		fewer = fmt.Sprintf(", %d skipped", tests.Skipped) + fewer
	}
	return passed + " tests passed" + fewer
}

// CheckResult is the result item for one check that ran. A pass says how many tests ran; a failure carries a digest
// line, or a cleaned excerpt when no format matched. gate is the check's type when a gate's own script wrote the
// output, else "". The output is valid UTF-8, decoded as Python's errors="replace" does.
func CheckResult(id string, outcome int, output string, tests TestCount, gate string) Result {
	if outcome == 0 {
		return Result{ID: id, Status: Passed, Detail: TestsPassed(tests)}
	}
	found := NewDigest(output, gate)
	if found.Structured() {
		return Result{ID: id, Status: Failed, Detail: found.Line()}
	}
	return Result{ID: id, Status: Failed, Detail: tail(found.Excerpt, maxRawDetail), Unstructured: true, Excerpt: found.Excerpt}
}

// Blocks says whether a result fails the run. A hook must not stop the commit behind the PR where the owner approves
// protected files, nor on a check skipped by the server config (fixed there, not by a commit): the server blocks both.
// Any other status, which only a mistake in a gate can make, always blocks; Python never has one.
func Blocks(item Result, hook bool) bool {
	switch item.Status {
	case Passed:
		return false
	case Skipped:
		return !hook
	case Failed:
		return !hook || item.ID != "protected-files" && !item.Deferred
	}
	return true
}

// ExitCode is 1 when any result blocks or there are none, else 0.
func ExitCode(results []Result, hook bool) int {
	for _, item := range results {
		if Blocks(item, hook) {
			return 1
		}
	}
	if len(results) == 0 {
		return 1
	}
	return 0
}
