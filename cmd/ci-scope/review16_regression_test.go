// Regressions from review round 16: 5xx on actions, null contact at the fresh check, repeated clipped lines.
package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestActionProxyErrorIsAnOutage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, status := range []int{502, 504} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		var out bytes.Buffer
		code := runAction(options{command: "rerun"}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, "agent-secret", &out)
		ts.Close()
		text := out.String()
		if code != 2 || strings.Contains(text, "tell the owner") || !strings.Contains(text, "may have been applied") || !strings.Contains(text, "next: the CI Scope server did not answer") {
			t.Fatalf("%d: exit=%d output=%q", status, code, text)
		}
	}
}

func TestFreshCheckNullContactNeedsTheGraceWait(t *testing.T) {
	calls := 0
	got, _ := doctorRestartCount(t, func(now, _ time.Time) (time.Time, string) {
		calls++
		if calls == 1 {
			return now, fmt.Sprintf(`{"recent":[],"agentSeenAt":%d}`, now.Add(-121*time.Second).UnixMilli())
		}
		return now, `{"recent":[],"agentSeenAt":null}`
	})
	if got != 0 {
		t.Fatal("kickstart on null contact without the 45 s wait")
	}
}

func TestWaitNeverRepeatsAClippedLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Unix(1_800_000_000, 0)
	polls := 0
	poll := func(time.Duration) (verdict, map[string]any, error) {
		polls++
		if polls > 3 {
			return verdict{state: "PASSED"}, map[string]any{}, nil
		}
		detail := strings.Repeat("x", 300) + fmt.Sprint(polls)
		job := map[string]any{"status": "running", "progress": []any{map[string]any{"id": "unit", "state": "running", "detail": detail}}}
		return verdict{state: "RUNNING", detail: "unit", job: job}, map[string]any{}, nil
	}
	var out bytes.Buffer
	waitLoop(options{timeout: 60}, target{repository: "owner/repo", head: testHead}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
	if n := strings.Count(out.String(), "CI Scope: RUNNING"); n != 1 {
		t.Fatalf("printed %d RUNNING lines: %q", n, out.String())
	}
}
