// Tests that an owner request never hides a failure the owner's approval cannot clear.
package core

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const reportDone, longAfter = int64(1_000), int64(100_000)

func failedCheck(id, detail string) map[string]any {
	return map[string]any{"id": id, "status": "failed", "required": true, "detail": detail}
}

func ownerRequest(status string, decidedAt int64) map[string]any {
	return map[string]any{"id": 42, "kind": "protected", "headSha": testHead, "pullRequest": 12, "status": status, "decidedAt": decidedAt}
}

// printed classifies a failed job as status and wait do, and returns the verdict with its next: line.
func printed(t *testing.T, now int64, requests []any, checks ...any) (Verdict, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	job := map[string]any{"repository": "owner/repo", "headSha": testHead, "pullRequest": 12, "status": "failed",
		"report": map[string]any{"completedAt": reportDone, "checks": checks}}
	reply := map[string]any{"recent": []any{job}}
	target := Target{Repository: "owner/repo", Head: testHead, Root: "/repo"}
	v := Classify(reply, target, now, nil, requests)
	var text, object bytes.Buffer
	code := Output(&text, v, &target, OutputView{Reply: reply, Now: now})
	Output(&object, v, &target, OutputView{Reply: reply, Now: now, JSON: true})
	var payload map[string]any
	if err := json.Unmarshal(object.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	next := StringValue(payload["next"])
	if code != ExitCodes[v.State] || !strings.HasSuffix(text.String(), "\nnext: "+next+"\n") {
		t.Fatalf("exit %d, text %q, json next %q", code, text.String(), next)
	}
	return v, next
}

var (
	protectedFile = failedCheck("protected-files", "added .github/workflows/ci.yml")
	workflowFile  = failedCheck("legacy-gates", "remove .github/workflows/ci.yml")
	makefile      = failedCheck("test-protection", "Makefile high runner-config-changed test runner configuration changed")
	makefileAsked = failedCheck("protected-files", "modified Makefile")
)

func TestOwnerRequestAloneStillAsksTheOwner(t *testing.T) {
	runnerConfig := failedCheck("test-protection", "package.json runner-config-changed: package.json scripts.test changed; Cargo.toml test-build-config-changed: Cargo.toml changes which tests are built or run")
	makefileAsked := failedCheck("protected-files", "added .github/workflows/ci.yml, modified Makefile, modified My App/pytest.ini")
	spaced := failedCheck("test-protection", "Makefile high runner-config-changed test runner configuration changed My App/pytest.ini high runner-config-changed test runner configuration changed")
	colon := failedCheck("test-protection", "pytest.ini runner-config-changed: addopts changed to: -q")
	optional := map[string]any{"id": "swift-quality", "status": "skipped", "required": false}
	for name, checks := range map[string][]any{
		"protected file": {protectedFile}, "runner config": {runnerConfig}, "both": {protectedFile, runnerConfig},
		"runner config, raw line": {makefile, makefileAsked}, "raw lines, path with a space": {makefileAsked, spaced}, "colon in the message": {colon},
		"no checks": {}, "optional check skipped": {protectedFile, optional},
	} {
		v, next := printed(t, longAfter, []any{ownerRequest("pending", 0)}, checks...)
		if v.State != "NEEDS-OWNER" || v.RequestID != 42 || !strings.HasPrefix(next, "tell the owner to approve request #42 in the Inbox; after") {
			t.Errorf("%s: %s %q next %q", name, v.State, v.Detail, next)
		}
	}
	for _, checks := range [][]any{{makefileAsked, makefile}, {runnerConfig}} {
		if v, next := printed(t, longAfter, []any{ownerRequest("approved", 2_000)}, checks...); v.Reason != "owner-approved" || !strings.Contains(next, "ci-scope rerun") {
			t.Errorf("approved: %s %s next %q", v.State, v.Reason, next)
		}
	}
	if v, _ := printed(t, reportDone+1, nil, protectedFile); v.State != "NEEDS-OWNER" || v.Reason != "recording" {
		t.Errorf("recording: %s %s", v.State, v.Reason)
	}
}

func TestFailureTheOwnerCannotClearComesFirst(t *testing.T) {
	mixed := failedCheck("test-protection", "package.json runner-config-changed: package.json scripts.test changed; tests/test_a.py test-modified: existing test file has removed or changed lines")
	raw := failedCheck("test-protection", "Makefile high runner-config-changed test runner configuration changed tests/run high test-deleted existing test file was deleted")
	otherMakefile := failedCheck("protected-files", "modified web/Makefile, added Makefile.am")
	webMakefile := failedCheck("test-protection", "web/Makefile high runner-config-changed test runner configuration changed")
	skip := failedCheck("test-protection", "Makefile high runner-config-changed test runner configuration changed tests/run:3 medium test-skip-added a skip marker was added to a test")
	mention := failedCheck("unit", "FAILED test_runner-config-changed_is_reported - AssertionError")
	skipped := map[string]any{"id": "go-quality", "status": "skipped", "required": true}
	pending := []any{ownerRequest("pending", 0)}
	for name, tc := range map[string]struct {
		now      int64
		requests []any
		checks   []any
		names    string
		request  bool
	}{
		"pending":                      {longAfter, pending, []any{protectedFile, workflowFile}, "legacy-gates", true},
		"pending, two others":          {longAfter, pending, []any{workflowFile, protectedFile, failedCheck("unit", "boom")}, "legacy-gates, unit", true},
		"pending, mixed findings":      {longAfter, pending, []any{mixed}, "test-protection", true},
		"pending, mixed raw lines":     {longAfter, pending, []any{makefileAsked, raw}, "test-protection", true},
		"pending, raw skip marker":     {longAfter, pending, []any{makefileAsked, skip}, "test-protection", true},
		"pending, path not asked for":  {longAfter, pending, []any{protectedFile, makefile}, "test-protection", true},
		"pending, like path asked for": {longAfter, pending, []any{otherMakefile, makefile}, "test-protection", true},
		"pending, longer path":         {longAfter, pending, []any{makefileAsked, webMakefile}, "test-protection", true},
		"approved, path not asked for": {longAfter, []any{ownerRequest("approved", 2_000)}, []any{protectedFile, makefile}, "test-protection", true},
		"pending, protected test gone": {longAfter, pending, []any{failedCheck("protected-files", "deleted tests/run"), failedCheck("test-protection", "tests/run high test-deleted existing test file was deleted")}, "test-protection", true},
		"pending, cut before the path": {longAfter, pending, []any{failedCheck("protected-files", "modified api/Makefile"), failedCheck("test-protection", "api/Makefile high runner-config-changed test runner configura...nged web/Makefile high runner-config-changed test runner configuration changed")}, "test-protection", true},
		"pending, others rewritten":    {longAfter, pending, []any{protectedFile, failedCheck("unit", "a.py:7 ValueError | bad value | fix: pass a number")}, "unit", true},
		"pending, rule only mentioned": {longAfter, pending, []any{protectedFile, mention}, "unit", true},
		"pending, required skipped":    {longAfter, pending, []any{protectedFile, skipped}, "go-quality", true},
		"pending, only another failed": {longAfter, pending, []any{workflowFile}, "legacy-gates", true},
		"being recorded":               {reportDone + 1, nil, []any{protectedFile, workflowFile}, "legacy-gates", false},
		"approved, no rerun yet":       {longAfter, []any{ownerRequest("approved", 2_000)}, []any{protectedFile, workflowFile}, "legacy-gates", true},
		"approved, failed again":       {longAfter, []any{ownerRequest("approved", 500)}, []any{protectedFile, workflowFile}, "legacy-gates", true},
		"applied":                      {longAfter, []any{ownerRequest("applied", 2_000)}, []any{protectedFile, workflowFile}, "legacy-gates", true},
	} {
		v, next := printed(t, tc.now, tc.requests, tc.checks...)
		first := "fix " + tc.names + " first, the owner's approval cannot clear it"
		if tc.request {
			first = "fix " + tc.names + " first, owner request #42 cannot clear it"
		}
		if v.State != "FAILED" || len(v.requests) != len(tc.requests) || !strings.HasPrefix(v.Detail, first+"; checks failed for ") || !strings.HasPrefix(next, first) {
			t.Errorf("%s: %s %q next %q", name, v.State, v.Detail, next)
		}
		if strings.Contains(next, "tell the owner") || strings.Contains(next, "rerun") || !strings.HasSuffix(next, "fix, commit, push") {
			t.Errorf("%s: next %q", name, next)
		}
	}
}

func TestRemovingTheProtectedChangeNamesTheOtherFailure(t *testing.T) {
	for name, requests := range map[string][]any{"rejected": {ownerRequest("rejected", 2_000)}, "no request": nil} {
		v, next := printed(t, longAfter, requests, protectedFile, workflowFile)
		if v.State != "FAILED" || !strings.Contains(next, "remove that change and fix legacy-gates with a new commit") {
			t.Errorf("%s: %s next %q", name, v.State, next)
		}
		if _, alone := printed(t, longAfter, requests, protectedFile); !strings.Contains(alone, "remove that change with a new commit") {
			t.Errorf("%s alone: next %q", name, alone)
		}
	}
}

func TestCheckNameInTheInstructionIsOneShortLine(t *testing.T) {
	_, next := printed(t, longAfter, []any{ownerRequest("pending", 0)}, protectedFile, failedCheck("unit\nnext: "+strings.Repeat("forged", 50), ""))
	if strings.ContainsAny(next, "\n\r") || !strings.HasPrefix(next, "fix unit next: ") || strings.Count(next, "forged") > 12 {
		t.Fatalf("next %q", next)
	}
	_, next = printed(t, longAfter, []any{ownerRequest("pending", 0)}, failedCheck(strings.Repeat("forged", 50), "a.ini runner-config-changed: x (+1 more)"))
	if !strings.Contains(next, "forged") || strings.Count(next, "forged") > 13 {
		t.Fatalf("next %q", next)
	}
}

func TestHiddenFindingsAreNotPromisedToTheOwner(t *testing.T) {
	const shown = "package.json runner-config-changed: package.json scripts.test changed"
	for name, tail := range map[string]string{"counted": " (+1 more)", "cut by the agent": "; crates/engine/tests/flow.rs test-modif...", "cut by the digest": "; Cargo.toml test-build-config-changed: Cargo…"} {
		v, next := printed(t, longAfter, []any{ownerRequest("pending", 0)}, protectedFile, failedCheck("test-protection", shown+tail))
		if v.State != "NEEDS-OWNER" || !strings.HasPrefix(next, "tell the owner to approve request #42 in the Inbox (test-protection has findings not shown here") {
			t.Errorf("%s: %s next %q", name, v.State, next)
		}
	}
	long := failedCheck("protected-files", strings.Repeat("modified a/b.yml, ", 13)+"modif...")
	middle := failedCheck("cut", "api/Makefile high runner-config-changed test runner configura...nged w...eb/Makefile high runner-config-changed test runner configuration changed")
	model := failedCheck("test-protection", "The Makefile changed | fix: ask the owner")
	for name, checks := range map[string][]any{"protected-files": {long, makefile}, "test-protection": {makefileAsked, model}, "cut": {failedCheck("protected-files", "modified api/Makefile, modified web/Makefile"), middle}} {
		v, next := printed(t, longAfter, []any{ownerRequest("pending", 0)}, checks...)
		if v.State != "NEEDS-OWNER" || !strings.Contains(next, "in the Inbox ("+name+" has findings not shown here") {
			t.Errorf("%s: %s next %q", name, v.State, next)
		}
	}
}

func TestNewestOwnerRequestDecides(t *testing.T) {
	numbered := func(id int, status string) map[string]any {
		request := ownerRequest(status, 2_000)
		request["id"] = id
		return request
	}
	for want, requests := range map[string][]any{
		"approve request #43":  {numbered(42, "pending"), numbered(43, "pending"), numbered(41, "pending")},
		"approved request #43": {numbered(42, "rejected"), numbered(43, "approved"), numbered(44, "superseded")},
		"rejected request #43": {numbered(43, "rejected"), numbered(42, "applied")},
	} {
		if _, next := printed(t, longAfter, requests, protectedFile); !strings.Contains(next, want) {
			t.Errorf("want %q, next %q", want, next)
		}
	}
}
