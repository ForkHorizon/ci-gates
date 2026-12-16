// Tests job and owner request classification.
package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestClassifyTerminalAndQueueStates(t *testing.T) {
	passed := classify(map[string]any{"recent": []any{map[string]any{"repository": "owner/repo", "headSha": testHead, "status": "succeeded"}}}, target{repository: "owner/repo", head: testHead}, 10, nil)
	if passed.state != "PASSED" || passed.detail == "" {
		t.Fatalf("unexpected passed verdict: %#v", passed)
	}
	queued := classify(map[string]any{"recent": []any{map[string]any{"repository": "owner/repo", "headSha": testHead, "status": "queued"}}, "agentSeenAt": int64(1), "queued": 2}, target{repository: "owner/repo", head: testHead}, 200_000, nil)
	if queued.state != "AGENT-OFFLINE" {
		t.Fatalf("stale agent should be offline: %#v", queued)
	}
}

func TestClassifyMissingAndUnpushed(t *testing.T) {
	untracked := false
	v := classify(map[string]any{"recent": []any{}}, target{repository: "owner/repo", head: testHead}, 0, &untracked)
	if v.state != "NOT-TRACKED" || v.reason != "not-pushed" {
		t.Fatalf("unexpected verdict: %#v", v)
	}
}

func TestShellCommandQuotesUserPaths(t *testing.T) {
	got := (target{flags: []string{"--root", "/tmp/a b"}}).command("wait")
	if got != "ci-scope wait --root '/tmp/a b'" {
		t.Fatalf("unexpected command: %s", got)
	}
}

const testHead = "0123456789abcdef0123456789abcdef01234567"

func TestFailedVerdictOwnerRequests(t *testing.T) {
	job := map[string]any{"headSha": testHead, "pullRequest": 12, "status": "failed"}
	plain := map[string]any{"checks": []any{map[string]any{"id": "unit", "status": "failed"}}}
	gated := map[string]any{"completedAt": 1000, "checks": []any{map[string]any{"id": "protected-files", "status": "failed"}}}
	request := func(status string) map[string]any {
		return map[string]any{"id": 42, "kind": "protected", "headSha": testHead, "pullRequest": 12, "status": status, "decidedAt": 2000}
	}
	for _, tc := range []struct {
		report        map[string]any
		requests      []any
		state, reason string
	}{
		{plain, nil, "FAILED", ""}, {gated, []any{request("pending")}, "NEEDS-OWNER", ""},
		{gated, []any{request("approved")}, "FAILED", "owner-approved"},
		{gated, []any{request("rejected")}, "FAILED", "owner-rejected"},
		{gated, nil, "FAILED", "owner-gated"},
	} {
		v := failedVerdict(job, tc.report, 100000, tc.requests)
		if v.state != tc.state || v.reason != tc.reason {
			t.Fatalf("got %#v, want %s %s", v, tc.state, tc.reason)
		}
	}
}

func TestRunningDetailWithoutCount(t *testing.T) {
	job := map[string]any{"status": "running", "headSha": testHead, "progressAt": 1000, "progress": []any{map[string]any{"id": "build", "state": "running"}}}
	if got := runningDetail(job, 4000); got != "build, last progress 3s ago" {
		t.Fatalf("detail=%q", got)
	}
}

func TestLargeCountsPrintAsIntegers(t *testing.T) {
	if got := counts(map[string]any{"current": 1000000.0, "total": 1234567.0}); got != "[1000000/1234567]" {
		t.Fatalf("counts=%q", got)
	}
}

func TestMalformedJobsAndEmptyOwnerRequests(t *testing.T) {
	v := classify(map[string]any{"recent": []any{nil}}, target{repository: "owner/repo", head: testHead}, 1, nil)
	if v.state != "ERROR" || v.reason != "server" {
		t.Fatalf("verdict=%#v", v)
	}
	var out bytes.Buffer
	output(&out, verdict{state: "PASSED"}, &target{head: testHead}, outputView{json: true})
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["ownerRequests"].([]any); !ok {
		t.Fatalf("ownerRequests=%v", payload["ownerRequests"])
	}
}
