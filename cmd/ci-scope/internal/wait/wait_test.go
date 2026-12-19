// Tests polling and recovery with a simulated clock.
package wait

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// testHead is the commit the wait tests ask about; the other packages' tests declare the same value.
const testHead = "0123456789abcdef0123456789abcdef01234567"

func TestWaitReturnsFinalVerdictWithoutSleeping(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"recent":[{"id":"job","repository":"owner/repo","headSha":%q,"status":"succeeded","updatedAt":1}]}`, testHead)
	}))
	defer ts.Close()
	start := time.Unix(1_800_000_000, 0)
	now := start
	sleeps := 0
	var output bytes.Buffer
	code := runWaitWith(core.Options{Timeout: 30}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, &output, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { sleeps++; now = now.Add(d) }})
	if code != 0 || sleeps != 0 || !strings.Contains(output.String(), "CI Scope: PASSED") {
		t.Fatalf("exit=%d sleeps=%d output=%q", code, sleeps, output.String())
	}
}

func TestWaitLoopRecoveryAndOwnerWindows(t *testing.T) {
	for _, tc := range []struct {
		name          string
		until         time.Duration
		before, after core.Verdict
		fail          bool
		want          int
		elapsed       time.Duration
	}{
		{"push appears", 60 * time.Second, core.Verdict{State: "NOT-TRACKED"}, core.Verdict{State: "PASSED"}, false, 0, 60 * time.Second},
		{"missing", 100 * time.Second, core.Verdict{State: "NOT-TRACKED"}, core.Verdict{State: "PASSED"}, false, 5, 90 * time.Second},
		{"not pushed", 0, core.Verdict{State: "NOT-TRACKED", Reason: "not-pushed"}, core.Verdict{}, false, 5, 0},
		{"server recovers", 30 * time.Second, core.Verdict{}, core.Verdict{State: "PASSED"}, true, 0, 30 * time.Second},
		{"server down", 70 * time.Second, core.Verdict{}, core.Verdict{State: "PASSED"}, true, 2, 60 * time.Second},
		{"owner recorded", 30 * time.Second, core.Verdict{State: "NEEDS-OWNER", Reason: "recording"}, core.Verdict{State: "NEEDS-OWNER", RequestID: 42}, false, 4, 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			start := time.Unix(1_800_000_000, 0)
			now := start
			var out bytes.Buffer
			poll := func(time.Duration) (core.Verdict, map[string]any, error) {
				if tc.until == 0 {
					return tc.before, nil, nil
				}
				if now.Sub(start) >= tc.until {
					return tc.after, nil, nil
				}
				if tc.fail {
					return core.Verdict{}, nil, errors.New("offline")
				}
				return tc.before, nil, nil
			}
			code := waitLoop(core.Options{Timeout: 120, JSON: true}, core.Target{Repository: "owner/repo", Head: testHead}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) { t.Error("unexpected restart") }})
			if code != tc.want || now.Sub(start) != tc.elapsed || !json.Valid(out.Bytes()) {
				t.Fatalf("exit=%d elapsed=%v output=%q", code, now.Sub(start), out.String())
			}
		})
	}
}

func TestWaitProgressCountsAndDedup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	var out bytes.Buffer
	poll := func(time.Duration) (core.Verdict, map[string]any, error) {
		elapsed := now.Sub(start)
		if elapsed >= 12*time.Second {
			return core.Verdict{State: "PASSED"}, nil, nil
		}
		current := 5.0
		if elapsed >= 6*time.Second {
			current = 2
		}
		progress := []any{map[string]any{"id": "unit", "state": "running", "current": current, "total": 10.0}}
		if elapsed >= 9*time.Second {
			progress = append(progress, map[string]any{"id": "late", "state": "running", "current": 1.0, "total": 4.0})
		}
		return core.Verdict{State: "RUNNING", Job: map[string]any{"progress": progress}}, nil, nil
	}
	code := waitLoop(core.Options{Timeout: 20}, core.Target{}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
	if code != 0 || strings.Count(out.String(), "CI Scope: RUNNING") != 3 || !strings.Contains(out.String(), "was 5, 6s ago") || !strings.Contains(out.String(), "was 1, 0s ago") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestWaitTimeoutUsesInjectedClockAndRepeatsInstruction(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; _, _ = fmt.Fprint(w, `{"recent":[]}`) }))
	defer ts.Close()
	start := time.Unix(1_800_000_000, 0)
	now := start
	var output bytes.Buffer
	code := runWaitWith(core.Options{Timeout: 6}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, &output, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }})
	if code != 3 || calls != 2 || !strings.Contains(output.String(), "ci-scope wait again (Bash timeout 600000 ms)") {
		t.Fatalf("exit=%d calls=%d output=%q", code, calls, output.String())
	}
}

func TestWaitRetriesServerFailureForSixtySeconds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(http.StatusServiceUnavailable) }))
	defer ts.Close()
	start := time.Unix(1_800_000_000, 0)
	now := start
	var output bytes.Buffer
	code := runWaitWith(core.Options{Timeout: 90}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, &output, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }})
	if code != 2 || calls < 20 {
		t.Fatalf("exit=%d calls=%d output=%q", code, calls, output.String())
	}
}

func TestWaitRequestsAtMostOneAgentRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	restarts := make(chan struct{}, 10)
	poll := func(time.Duration) (core.Verdict, map[string]any, error) {
		if now.Sub(start) >= 135*time.Second {
			return core.Verdict{State: "PASSED"}, nil, nil
		}
		return core.Verdict{State: "AGENT-OFFLINE"}, nil, nil
	}
	var out bytes.Buffer
	code := waitLoop(core.Options{Timeout: 150, JSON: true}, core.Target{}, &out, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll:  poll, restart: func(context.Context) { restarts <- struct{}{} },
	})
	if code != 0 {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
	select {
	case <-restarts:
	case <-time.After(time.Second):
		t.Fatal("restart was not requested")
	}
	select {
	case <-restarts:
		t.Fatal("restart requested more than once")
	default:
	}
}

func TestWaitMarksOnlyFinalAndOwnerVerdicts(t *testing.T) {
	for _, tc := range []struct {
		state  string
		id     int64
		marked bool
	}{
		{"PASSED", 0, true}, {"NEEDS-OWNER", 42, true}, {"RUNNING", 0, false},
	} {
		t.Run(tc.state, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			now := time.Unix(1_800_000_000, 0)
			var out bytes.Buffer
			poll := func(time.Duration) (core.Verdict, map[string]any, error) {
				return core.Verdict{State: tc.state, RequestID: tc.id, Job: map[string]any{"id": "job", "updatedAt": 1}}, nil, nil
			}
			waitLoop(core.Options{Timeout: 1, JSON: true}, core.Target{}, &out, waitServices{
				clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
				poll:  poll, restart: func(context.Context) {},
			})
			entries, err := os.ReadDir(filepath.Join(home, ".cache/ci-scope/shown"))
			if (err == nil && len(entries) > 0) != tc.marked {
				t.Fatalf("marked=%v entries=%v err=%v", tc.marked, entries, err)
			}
		})
	}
}

func TestWaitTimeoutKeepsQueuedJob(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Unix(1_800_000_000, 0)
	job := map[string]any{"id": "job", "status": "queued"}
	poll := func(time.Duration) (core.Verdict, map[string]any, error) {
		return core.Verdict{State: "QUEUED", Detail: "waiting", Job: job}, map[string]any{}, nil
	}
	var out bytes.Buffer
	code := waitLoop(core.Options{Timeout: 6, JSON: true}, core.Target{Repository: "owner/repo", Head: testHead}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || code != 3 || got["state"] != "QUEUED" || got["job"] == nil || got["exitCode"] != float64(3) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestInterruptedWaitJSONHasContractFields(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	code := interruptedWait(&out, core.Options{JSON: true}, core.Target{Repository: "owner/repo", Head: testHead}, nil, nil)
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
	code := runWaitWith(core.Options{Timeout: 30}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, &out, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { sleeps++; now = now.Add(d) }})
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
	code := runWaitWith(core.Options{Timeout: 120}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, &out, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }})
	if code != 4 || now.Sub(start) < 9*time.Second || !strings.Contains(out.String(), "#42") {
		t.Fatalf("exit=%d elapsed=%s output=%q", code, now.Sub(start), out.String())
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
		poll := func(time.Duration) (core.Verdict, map[string]any, error) {
			return core.Verdict{State: tc.last, Detail: "seen", Job: job}, map[string]any{}, nil
		}
		var out bytes.Buffer
		code := waitLoop(core.Options{Timeout: 30}, core.Target{Repository: "owner/repo", Head: testHead}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
		text := out.String()
		if code != 3 || !strings.Contains(text, "CI Scope: "+tc.want+" — ") || !strings.Contains(text[strings.LastIndex(text, "next:"):], tc.next) {
			t.Fatalf("%s: exit=%d output=%q", tc.last, code, text)
		}
	}
}

func TestWaitTimeoutDuringOwnerRecordingExitsFour(t *testing.T) {
	v := TimeoutVerdict(core.Verdict{State: "NEEDS-OWNER", Reason: "recording"})
	var out bytes.Buffer
	if code := core.Output(&out, v, &core.Target{Repository: "owner/repo", Head: testHead}, core.OutputView{}); code != 4 || !strings.Contains(out.String(), "wait again") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}
