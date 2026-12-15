// Regressions from review round 10: timeout state, interrupt JSON shape, refused-restart cooldown.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitTimeoutKeepsQueuedJob(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Unix(1_800_000_000, 0)
	job := map[string]any{"id": "job", "status": "queued"}
	poll := func(time.Duration) (verdict, map[string]any, error) {
		return verdict{state: "QUEUED", detail: "waiting", job: job}, map[string]any{}, nil
	}
	var out bytes.Buffer
	code := waitLoop(options{timeout: 6, json: true}, target{repository: "owner/repo", head: testHead}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || code != 3 || got["state"] != "QUEUED" || got["job"] == nil || got["exitCode"] != float64(3) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestInterruptedWaitJSONHasContractFields(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	code := interruptedWait(&out, options{json: true}, target{repository: "owner/repo", head: testHead}, nil, nil)
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || code != 130 || got["exitCode"] != float64(130) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
	for _, key := range []string{"state", "exitCode", "job", "sinceProgressMs", "agentSeenAt", "stallMs", "ownerRequests", "next"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("missing %s in %q", key, out.String())
		}
	}
}

func TestRefusedRestartLeavesNoCooldown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
		_, _ = fmt.Fprint(w, `{"unavailable":true}`)
	}))
	defer ts.Close()
	oldLaunch := launchAgentCall
	defer func() { launchAgentCall = oldLaunch }()
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		if op == "kickstart" {
			t.Fatal("kickstart while the server is unavailable")
		}
		return true, "running", ts.URL
	}
	if ok, _, _ := safeKickstart(server{base: ts.URL}, ts.URL, false); ok {
		t.Fatal("restart was not refused")
	}
	lock, refusal := lockRestart()
	if refusal != "" {
		t.Fatalf("refused restart left a cooldown: %s", refusal)
	}
	unlockRestart(lock)
}

func failedJobServer(completedAt int64, gate string, requestsAfter int32) *httptest.Server {
	var requestCalls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/changes/status") {
			if requestCalls.Add(1) > requestsAfter {
				_, _ = fmt.Fprintf(w, `{"requests":[{"id":42,"kind":"protected","headSha":%q,"pullRequest":12,"status":"pending"}]}`, testHead)
				return
			}
			_, _ = fmt.Fprint(w, `{"requests":[]}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"recent":[{"id":"job","repository":"owner/repo","headSha":%q,"pullRequest":12,"status":"failed","updatedAt":1,"report":{"status":"failed","completedAt":%d,"checks":[{"id":%q,"status":"failed","required":true}]}}]}`, testHead, completedAt, gate)
	}))
}

func TestWaitStopsOnFailedJob(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Unix(1_800_000_000, 0)
	ts := failedJobServer(now.UnixMilli()-1000, "unit", 1000)
	defer ts.Close()
	sleeps := 0
	var out bytes.Buffer
	code := runWaitWith(options{timeout: 30}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, &out, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { sleeps++; now = now.Add(d) }})
	if code != 1 || sleeps != 0 || !strings.Contains(out.String(), "CI Scope: FAILED") {
		t.Fatalf("exit=%d sleeps=%d output=%q", code, sleeps, out.String())
	}
}

func TestWaitOwnerGatedFailureBecomesNeedsOwner(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Unix(1_800_000_000, 0)
	start := now
	ts := failedJobServer(now.UnixMilli()-30000, "protected-files", 4)
	defer ts.Close()
	var out bytes.Buffer
	code := runWaitWith(options{timeout: 120}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, &out, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }})
	if code != 4 || now.Sub(start) < 9*time.Second || !strings.Contains(out.String(), "#42") {
		t.Fatalf("exit=%d elapsed=%s output=%q", code, now.Sub(start), out.String())
	}
}

func TestFutureRestartStampDoesNotBlockForever(t *testing.T) {
	future := float64(time.Now().Add(365*24*time.Hour).UnixNano()) / 1e9
	if recentRestart(future, nil, time.Now()) {
		t.Fatal("a far-future stamp blocks restarts")
	}
	if !recentRestart(float64(time.Now().Add(10*time.Second).UnixNano())/1e9, nil, time.Now()) {
		t.Fatal("a stamp slightly ahead must still count as recent")
	}
}

func TestStatusKeepsLongNamesAndRedactsTokens(t *testing.T) {
	text := "FAIL internal/server/handlers_test.go:123 ForkHorizon/a-really-long-repository-name-here feature/some-very-long-branch-name-for-tests"
	if got := redact(text, nil); got != text {
		t.Fatalf("ordinary values hidden: %q", got)
	}
	for _, secret := range []string{"x9Kq2Lm7Pz4Rt8Vw1Yb6Nc3Hd5Fg0Js2Ak", "ghp_shortbutprefixed", "aGVsbG8gd29ybGQ0MTIzNDU2Nzg5MGFiY2Rl"} {
		if got := redactLog("log "+secret, nil); got != "log [redacted]" {
			t.Fatalf("token-like value kept: %q", got)
		}
	}
}

func TestWaitTimeoutKeepsAgentOfflineAndNotYetTracked(t *testing.T) {
	for _, tc := range []struct{ last, want, next string }{
		{"AGENT-OFFLINE", "AGENT-OFFLINE", "agent"},
		{"NOT-TRACKED", "QUEUED", "wait again"},
		{"RUNNING", "RUNNING", "wait again"},
	} {
		t.Setenv("HOME", t.TempDir())
		now := time.Unix(1_800_000_000, 0)
		job := map[string]any{"id": "job", "status": "queued"}
		if tc.last == "NOT-TRACKED" {
			job = nil
		}
		poll := func(time.Duration) (verdict, map[string]any, error) {
			return verdict{state: tc.last, detail: "seen", job: job}, map[string]any{}, nil
		}
		var out bytes.Buffer
		code := waitLoop(options{timeout: 30}, target{repository: "owner/repo", head: testHead}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
		text := out.String()
		if code != 3 || !strings.Contains(text, "CI Scope: "+tc.want+" — ") || !strings.Contains(text[strings.LastIndex(text, "next:"):], tc.next) {
			t.Fatalf("%s: exit=%d output=%q", tc.last, code, text)
		}
	}
}
