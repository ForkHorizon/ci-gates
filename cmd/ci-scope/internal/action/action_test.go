// Tests the rerun and cancel actions: timeouts, outages and resets that may have been applied.
package action

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// testHead is the commit the action tests ask about; the other packages' tests declare the same value.
const testHead = "0123456789abcdef0123456789abcdef01234567"

func TestActionTimeoutSaysItMayHaveBeenApplied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			<-release
		}
		_, _ = w.Write([]byte(`{"recent":[]}`))
	}))
	defer ts.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	code := RunAction(core.Options{Command: "rerun"}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL, Ctx: ctx}, "agent-secret", &out)
	if code != 2 || !strings.Contains(out.String(), "the rerun may have been applied") || !strings.Contains(out.String(), "next: the CI Scope server did not answer") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestActionProxyErrorIsAnOutage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, status := range []int{502, 504} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		var out bytes.Buffer
		code := RunAction(core.Options{Command: "rerun"}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, "agent-secret", &out)
		ts.Close()
		text := out.String()
		if code != 2 || strings.Contains(text, "tell the owner") || !strings.Contains(text, "may have been applied") || !strings.Contains(text, "next: the CI Scope server did not answer") {
			t.Fatalf("%d: exit=%d output=%q", status, code, text)
		}
	}
}

func TestResetAfterActionWasSentMayHaveBeenApplied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		_, _ = w.Write([]byte(`{"recent":[]}`))
	}))
	defer ts.Close()
	var out bytes.Buffer
	code := RunAction(core.Options{Command: "rerun"}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, "agent-secret", &out)
	if code != 2 || !strings.Contains(out.String(), "the rerun may have been applied") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	base := closed.URL
	closed.Close()
	out.Reset()
	if RunAction(core.Options{Command: "rerun"}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: base}, "agent-secret", &out); !strings.Contains(out.String(), "cannot reach the CI Scope server") {
		t.Fatalf("closed port: %q", out.String())
	}
}

func TestCancelClaimRaceAndCompletedCancellation(t *testing.T) {
	before := []map[string]any{{"id": "job", "status": "queued", "attempts": 0.0}}
	after := []map[string]any{{"id": "job", "status": "leased", "stopping": "cancel", "attempts": 1.0, "leasedAt": 123.0}}
	after[0]["repository"], after[0]["headSha"] = "owner/repo", testHead
	if job, ambiguous := CanceledCandidate(after, before, 1, 1.0); job == nil || ambiguous {
		t.Fatal("single claimed job should show cancellation")
	}
	after[0]["status"] = "cancelled"
	after[0]["report"] = map[string]any{"checks": []any{}}
	reply := map[string]any{"recent": []any{after[0]}}
	v := cancelOutcome(core.Target{Repository: "owner/repo", Head: testHead}, core.Server{}, map[string]any{"cancelled": 1.0, "matched": 1.0}, reply, before)
	if v.State != "RUNNING" || v.Detail != "cancel requested for "+testHead[:7] {
		t.Fatalf("verdict=%#v", v)
	}
}

func TestCompletedCancelAfterClaimWithoutStopping(t *testing.T) {
	before := []map[string]any{{"id": "job", "status": "queued", "attempts": 0.0}}
	after := []map[string]any{{"id": "job", "status": "cancelled", "attempts": 1.0, "leasedAt": 123.0, "report": map[string]any{}}}
	if job, ambiguous := CanceledCandidate(after, before, 1, 1.0); job == nil || ambiguous {
		t.Fatal("completed cancellation was not recognized")
	}
}

func TestCancelCompletedRunningJobReportsRequest(t *testing.T) {
	before := []map[string]any{{"id": "job", "status": "running", "attempts": 1.0}}
	reply := map[string]any{"recent": []any{map[string]any{
		"id": "job", "repository": "owner/repo", "headSha": testHead,
		"status": "cancelled", "attempts": 1.0, "report": map[string]any{},
	}}}
	v := cancelOutcome(core.Target{Repository: "owner/repo", Head: testHead}, core.Server{},
		map[string]any{"cancelled": 1.0, "matched": 1.0}, reply, before)
	if v.State != "RUNNING" || v.Detail != "cancel requested for "+testHead[:7] {
		t.Fatalf("verdict=%#v", v)
	}
}

func TestQueuedCancellationAfterLeaseExpiry(t *testing.T) {
	before := []map[string]any{{"id": "job", "status": "running", "attempts": 1.0}}
	reply := map[string]any{"recent": []any{map[string]any{
		"id": "job", "repository": "owner/repo", "headSha": testHead,
		"status": "cancelled", "attempts": 1.0,
	}}}
	v := cancelOutcome(core.Target{Repository: "owner/repo", Head: testHead}, core.Server{},
		map[string]any{"cancelled": 1.0, "matched": 1.0}, reply, before)
	if v.State != "CANCELLED" {
		t.Fatalf("verdict=%#v", v)
	}
}

func TestCancelAfterFailedPreflight(t *testing.T) {
	jobs := []map[string]any{{"id": "job", "status": "running", "stopping": "cancel"}}
	got, ambiguous := CanceledCandidate(jobs, nil, 1, 1)
	if ambiguous || got == nil {
		t.Fatal("single running cancellation should be reported")
	}
}

func TestRefusalStatusSurvivesTruncatedBody(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(404)
	}))
	defer ts.Close()
	var out bytes.Buffer
	code := RunAction(core.Options{Command: "rerun"}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, "agent", &out)
	if code != 5 || !strings.Contains(out.String(), "NOT-TRACKED") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}
