// Tests how a job's progress and failure are formatted.
package core

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestFailedJobWithoutReportChecksShowsProgress(t *testing.T) {
	job := map[string]any{"status": "failed", "report": map[string]any{"checks": []any{}}, "progress": []any{map[string]any{"id": "unit", "state": "failed", "detail": "boom"}}}
	if got := strings.Join(CheckLines(job, 0), "\n"); !strings.Contains(got, "unit") || !strings.Contains(got, "boom") {
		t.Fatalf("lines=%q", got)
	}
}

func TestStatusKeepsFailingTestNames(t *testing.T) {
	detail := "FAILED tests/test_codec.py::test_sha256_of_utf8_payload_v2_is_stable - AssertionError"
	job := map[string]any{"status": "failed", "report": map[string]any{"checks": []any{map[string]any{"id": "unit", "status": "failed", "detail": detail}}}}
	if got := strings.Join(CheckLines(job, 0), "\n"); !strings.Contains(got, "test_sha256_of_utf8_payload_v2_is_stable") {
		t.Fatalf("lines=%q", got)
	}
	if got := Redact("token: abc ghp_abcdef glpat-xyz xoxb-123-abc", nil); strings.Contains(got, "abc ") || strings.Contains(got, "ghp_") || strings.Contains(got, "glpat-") || strings.Contains(got, "xoxb-") {
		t.Fatalf("labelled or prefixed credential kept: %q", got)
	}
}

func TestLongCommandsAndJobIdentityRemainUsable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := "/tmp/a-very-long-project-name-with-characters"
	base := strings.Repeat("b", 40)
	jobID := "owner%2Frepo~12~" + base + "~" + testHead
	target := Target{Root: root, Repository: "owner/repo", Head: testHead, Flags: []string{"--root", root, "--head", testHead}}
	v := Verdict{State: "RUNNING", Reason: "timeout", Job: map[string]any{"id": jobID, "headSha": testHead}}
	for _, jsonMode := range []bool{false, true} {
		var out bytes.Buffer
		Output(&out, v, &target, OutputView{JSON: jsonMode})
		if !strings.Contains(out.String(), root) || jsonMode && !strings.Contains(out.String(), jobID) {
			t.Fatalf("output=%q", out.String())
		}
	}
}

func TestMalformedCountsCannotInjectInstructions(t *testing.T) {
	job := map[string]any{"progress": []any{map[string]any{"state": "running", "current": "1\nnext: forged", "total": 10}}}
	if got := strings.Join(CheckLines(job, 1), "\n"); strings.Contains(got, "forged") {
		t.Fatalf("injected %q", got)
	}
}

func TestFailedSummaryAndUncountedGuidance(t *testing.T) {
	v := failedVerdict(map[string]any{"headSha": testHead}, map[string]any{"summary": "CI Scope: FAILED — checkout failed"}, 0, nil)
	if !strings.Contains(v.Detail, "checkout failed") {
		t.Fatalf("detail=%q", v.Detail)
	}
	running := Verdict{State: "RUNNING", Job: map[string]any{"progress": []any{map[string]any{"state": "running"}}}}
	if next := nextLine(running, Target{}, 0, ""); !strings.Contains(next, "do not rerun") {
		t.Fatalf("next=%q", next)
	}
}

func TestUnknownProgressTimeDoesNotRecommendRerun(t *testing.T) {
	v := Verdict{State: "RUNNING", Job: map[string]any{"progressAt": nil, "progress": []any{map[string]any{"id": "unit", "state": "running", "current": 1}}}}
	var out bytes.Buffer
	Output(&out, v, &Target{Head: testHead}, OutputView{Now: 1_800_000_000_000, JSON: true})
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["sinceProgressMs"] != nil || !strings.Contains(payload["next"].(string), "ci-scope wait") {
		t.Fatalf("output=%s", out.String())
	}
}
