// Regressions from review round 14: launchd state, empty report checks, count-less steps, commit SHAs.
package main

import (
	"strings"
	"testing"
)

func TestLaunchStateIsTheServiceState(t *testing.T) {
	out := "gui/501/com.forkhorizon.ci-scope.agent = {\n\tactive count = 1\n\tstate = running\n\tendpoints = {\n\t\tstate = active\n\t}\n\tjob state = uninitialized\n}\n"
	if got := launchState([]byte(out)); got != "running" {
		t.Fatalf("state=%q", got)
	}
}

func TestFailedJobWithoutReportChecksShowsProgress(t *testing.T) {
	job := map[string]any{"status": "failed", "report": map[string]any{"checks": []any{}}, "progress": []any{map[string]any{"id": "unit", "state": "failed", "detail": "boom"}}}
	if got := strings.Join(checkLines(job, 0), "\n"); !strings.Contains(got, "unit") || !strings.Contains(got, "boom") {
		t.Fatalf("lines=%q", got)
	}
}

func TestRunningDetailWithoutCount(t *testing.T) {
	job := map[string]any{"status": "running", "headSha": testHead, "progressAt": 1000, "progress": []any{map[string]any{"id": "build", "state": "running"}}}
	if got := runningDetail(job, 4000); got != "build, last progress 3s ago" {
		t.Fatalf("detail=%q", got)
	}
}

func TestCommitShasStayReadable(t *testing.T) {
	sha := strings.Repeat("c1", 20)
	if got := redact("base "+sha+" differs", nil); got != "base "+sha+" differs" {
		t.Fatalf("got %q", got)
	}
}
