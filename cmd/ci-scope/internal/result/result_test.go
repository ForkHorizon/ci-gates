// Tests the blocking rule, the test count and the result items made from failed checks.
package result

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBlocks(t *testing.T) {
	t.Parallel()
	for _, status := range []string{Passed, Failed, Skipped} {
		for _, id := range []string{"code-linter", "protected-files"} {
			for _, deferred := range []bool{false, true} {
				for _, hook := range []bool{false, true} {
					want := false
					switch {
					case status == Failed && !hook, status == Skipped && !hook:
						want = true
					case status == Failed && hook:
						want = id == "code-linter" && !deferred
					}
					t.Run(fmt.Sprintf("%s %s deferred=%t hook=%t", status, id, deferred, hook), func(t *testing.T) {
						t.Parallel()
						if got := Blocks(Result{ID: id, Status: status, Deferred: deferred}, hook); got != want {
							t.Fatalf("blocks: %t", got)
						}
					})
				}
			}
		}
	}
}

func TestTestsPassedShowsPassedAndSkippedApart(t *testing.T) {
	t.Parallel()
	for tests, want := range map[TestCount]string{
		{4, 4, 0}: "4 tests passed",
		{4, 4, 1}: "3 tests passed, 1 skipped",
		{1, 1, 1}: "0 tests passed, 1 skipped",
		{7, 9, 0}: "7 of 9 tests passed: 2 fewer than expected",
		{7, 9, 1}: "6 of 9 tests passed, 1 skipped: 2 fewer than expected",
		{9, 7, 0}: "9 tests passed",
		{0, 5, 0}: "",
	} {
		if got := TestsPassed(tests); got != want {
			t.Errorf("%+v: %q, want %q", tests, got, want)
		}
	}
}

func TestAnUnknownStatusIsAFailure(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"", "running", "error", "Passed"} {
		results := []Result{{ID: "a", Status: Passed}, {ID: "protected-files", Status: status, Deferred: true}}
		if got := VerdictLine(results); !strings.HasPrefix(got, "CI Scope: FAILED — protected-files: failed") {
			t.Errorf("%q: %s", status, got)
		}
		if ExitCode(results, false) != 1 || ExitCode(results, true) != 1 {
			t.Errorf("%q does not block", status)
		}
	}
}

func TestTheTagsLeaveOutWhatIsNotSet(t *testing.T) {
	t.Parallel()
	for want, item := range map[string]Result{
		`{"id":"a","status":"passed","detail":""}`: {ID: "a", Status: Passed},
		`{"id":"a","status":"failed","detail":"d","unstructured":true,"excerpt":"e","deferred":true}`: {
			ID: "a", Status: Failed, Detail: "d", Unstructured: true, Excerpt: "e", Deferred: true,
		},
	} {
		if got, err := json.Marshal(item); err != nil || string(got) != want {
			t.Errorf("%s, error %v; want %s", got, err, want)
		}
	}
}

func TestCountUnknownIsPythonsText(t *testing.T) {
	t.Parallel()
	if CountUnknown != "test count unknown: no test result was recognised in the output" {
		t.Error(CountUnknown)
	}
}

func TestClipWithoutRoom(t *testing.T) {
	t.Parallel()
	for limit, want := range map[int]string{-9: cut, 0: cut, 1: cut, 2: cut + "f", 5: "a" + cut + "def", 6: "abcdef"} {
		if got := Clip("abcdef", limit); got != want {
			t.Errorf("%d: %q, want %q", limit, got, want)
		}
	}
}

func TestAStructuredFailureHasTheDigestLineAsDetail(t *testing.T) {
	t.Parallel()
	item := CheckResult("code-linter", 1, progress+annotated, TestCount{}, "")
	if item.Status != Failed || !strings.HasPrefix(item.Detail, "src/a.ts:1 file_length") || item.Unstructured || item.Excerpt != "" {
		t.Fatalf("%+v", item)
	}
	if line := VerdictLine([]Result{item}); !strings.Contains(line, "code-linter: src/a.ts:1 file_length") {
		t.Fatal(line)
	}
}

func TestAnUnstructuredFailureCarriesABoundedExcerpt(t *testing.T) {
	t.Parallel()
	item := CheckResult("web-tests", 1, strings.Repeat("x\n", 20_000)+"Error: Cannot find package 'esbuild'\n", TestCount{}, "")
	if !item.Unstructured || utf8.RuneCountInString(item.Detail) != maxRawDetail || utf8.RuneCountInString(item.Excerpt) != maxExcerpt {
		t.Fatalf("unstructured=%t, detail %d, excerpt %d", item.Unstructured, len(item.Detail), len(item.Excerpt))
	}
	if !strings.HasSuffix(strings.TrimSpace(item.Excerpt), "esbuild'") || !strings.HasSuffix(item.Excerpt, item.Detail) {
		t.Fatal("the end of the output is not kept")
	}
}
