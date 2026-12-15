// Tests polling and recovery with a simulated clock.
package main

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
	"testing"
	"time"
)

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
	code := runWaitWith(options{timeout: 30}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, &output, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { sleeps++; now = now.Add(d) }})
	if code != 0 || sleeps != 0 || !strings.Contains(output.String(), "CI Scope: PASSED") {
		t.Fatalf("exit=%d sleeps=%d output=%q", code, sleeps, output.String())
	}
}

func TestWaitLoopRecoveryAndOwnerWindows(t *testing.T) {
	for _, tc := range []struct {
		name          string
		until         time.Duration
		before, after verdict
		fail          bool
		want          int
		elapsed       time.Duration
	}{
		{"push appears", 60 * time.Second, verdict{state: "NOT-TRACKED"}, verdict{state: "PASSED"}, false, 0, 60 * time.Second},
		{"missing", 100 * time.Second, verdict{state: "NOT-TRACKED"}, verdict{state: "PASSED"}, false, 5, 90 * time.Second},
		{"not pushed", 0, verdict{state: "NOT-TRACKED", reason: "not-pushed"}, verdict{}, false, 5, 0},
		{"server recovers", 30 * time.Second, verdict{}, verdict{state: "PASSED"}, true, 0, 30 * time.Second},
		{"server down", 70 * time.Second, verdict{}, verdict{state: "PASSED"}, true, 2, 60 * time.Second},
		{"owner recorded", 30 * time.Second, verdict{state: "NEEDS-OWNER", reason: "recording"}, verdict{state: "NEEDS-OWNER", requestID: 42}, false, 4, 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			start := time.Unix(1_800_000_000, 0)
			now := start
			var out bytes.Buffer
			poll := func(time.Duration) (verdict, map[string]any, error) {
				if tc.until == 0 {
					return tc.before, nil, nil
				}
				if now.Sub(start) >= tc.until {
					return tc.after, nil, nil
				}
				if tc.fail {
					return verdict{}, nil, errors.New("offline")
				}
				return tc.before, nil, nil
			}
			code := waitLoop(options{timeout: 120, json: true}, target{repository: "owner/repo", head: testHead}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) { t.Error("unexpected restart") }})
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
	poll := func(time.Duration) (verdict, map[string]any, error) {
		elapsed := now.Sub(start)
		if elapsed >= 12*time.Second {
			return verdict{state: "PASSED"}, nil, nil
		}
		current := 5.0
		if elapsed >= 6*time.Second {
			current = 2
		}
		progress := []any{map[string]any{"id": "unit", "state": "running", "current": current, "total": 10.0}}
		if elapsed >= 9*time.Second {
			progress = append(progress, map[string]any{"id": "late", "state": "running", "current": 1.0, "total": 4.0})
		}
		return verdict{state: "RUNNING", job: map[string]any{"progress": progress}}, nil, nil
	}
	code := waitLoop(options{timeout: 20}, target{}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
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
	code := runWaitWith(options{timeout: 6}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, &output, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }})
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
	code := runWaitWith(options{timeout: 90}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, &output, waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }})
	if code != 2 || calls < 20 {
		t.Fatalf("exit=%d calls=%d output=%q", code, calls, output.String())
	}
}

func TestWaitRequestsAtMostOneAgentRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	restarts := make(chan struct{}, 10)
	poll := func(time.Duration) (verdict, map[string]any, error) {
		if now.Sub(start) >= 135*time.Second {
			return verdict{state: "PASSED"}, nil, nil
		}
		return verdict{state: "AGENT-OFFLINE"}, nil, nil
	}
	var out bytes.Buffer
	code := waitLoop(options{timeout: 150, json: true}, target{}, &out, waitServices{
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
			poll := func(time.Duration) (verdict, map[string]any, error) {
				return verdict{state: tc.state, requestID: tc.id, job: map[string]any{"id": "job", "updatedAt": 1}}, nil, nil
			}
			waitLoop(options{timeout: 1, json: true}, target{}, &out, waitServices{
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
