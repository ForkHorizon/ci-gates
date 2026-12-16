// Tests the wait polling loop: clipped lines and the not-tracked boundary probe.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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

func TestFailedBoundaryProbeKeepsNotTracked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	poll := func(time.Duration) (verdict, map[string]any, error) {
		if now.Sub(start) >= 90*time.Second {
			return verdict{}, nil, errors.New("down")
		}
		return verdict{state: "NOT-TRACKED"}, map[string]any{}, nil
	}
	code := waitLoop(options{timeout: 300}, target{repository: "owner/repo", head: testHead}, &bytes.Buffer{}, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
	if code != 5 || now.Sub(start) > 95*time.Second {
		t.Fatalf("exit=%d elapsed=%s", code, now.Sub(start))
	}
}

func TestOutageBeforeNinetySecondsKeepsNotTracked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, failFrom := range []time.Duration{30 * time.Second, 85 * time.Second, 90 * time.Second} {
		start := time.Unix(1_800_000_000, 0)
		now := start
		poll := func(budget time.Duration) (verdict, map[string]any, error) {
			if now.Sub(start) >= failFrom {
				now = now.Add(budget) // a server that hangs until the budget runs out
				return verdict{}, nil, errors.New("down")
			}
			return verdict{state: "NOT-TRACKED"}, map[string]any{}, nil
		}
		code := waitLoop(options{timeout: 300}, target{repository: "owner/repo", head: testHead}, &bytes.Buffer{}, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
		if code != 5 || now.Sub(start) > 95*time.Second {
			t.Fatalf("outage from %s: exit=%d elapsed=%s", failFrom, code, now.Sub(start))
		}
	}
}

func TestOutageWithoutNotTrackedStillEndsAfterSixtySeconds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	poll := func(time.Duration) (verdict, map[string]any, error) {
		if now.Sub(start) >= 10*time.Second {
			return verdict{}, nil, errors.New("down")
		}
		return verdict{state: "RUNNING"}, map[string]any{}, nil
	}
	code := waitLoop(options{timeout: 300}, target{repository: "owner/repo", head: testHead}, &bytes.Buffer{}, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
	if code != 2 || now.Sub(start) > 80*time.Second {
		t.Fatalf("exit=%d elapsed=%s", code, now.Sub(start))
	}
}

func TestSlowOutageNeverRunsTwoFinalProbes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for failFrom := 20 * time.Second; failFrom <= 30*time.Second; failFrom += 250 * time.Millisecond {
		start := time.Unix(1_800_000_000, 0)
		now := start
		poll := func(budget time.Duration) (verdict, map[string]any, error) {
			if now.Sub(start) >= failFrom {
				now = now.Add(minDuration(budget, 5*time.Second))
				return verdict{}, nil, errors.New("down")
			}
			return verdict{state: "NOT-TRACKED"}, map[string]any{}, nil
		}
		code := waitLoop(options{timeout: 300}, target{repository: "owner/repo", head: testHead}, &bytes.Buffer{}, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
		if code != 5 && code != 2 || now.Sub(start) > 95*time.Second {
			t.Fatalf("outage from %s: exit=%d elapsed=%s", failFrom, code, now.Sub(start))
		}
	}
}

func TestWaitResetsOfflineOnServerFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	poll := func(time.Duration) (verdict, map[string]any, error) {
		elapsed := now.Sub(start)
		if elapsed >= 150*time.Second {
			return verdict{state: "PASSED"}, nil, nil
		}
		if elapsed >= 57*time.Second && elapsed < 114*time.Second {
			return verdict{}, nil, context.DeadlineExceeded
		}
		return verdict{state: "AGENT-OFFLINE"}, nil, nil
	}
	restarts := make(chan struct{}, 1)
	var out bytes.Buffer
	code := waitLoop(options{timeout: 180, json: true}, target{}, &out, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll:  poll, restart: func(context.Context) { restarts <- struct{}{} },
	})
	if code != 0 {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
	select {
	case <-restarts:
		t.Fatal("restart after discontinuous offline observations")
	default:
	}
}

func TestWaitRejectsReadTokenPromptly(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer ts.Close()
	now := time.Unix(1_800_000_000, 0)
	var out bytes.Buffer
	code := runWaitWith(options{timeout: 10, json: true}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, &out, waitClock{
		now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) },
	})
	if code != 2 || !strings.Contains(out.String(), "read token") || !json.Valid(out.Bytes()) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestWaitShiftedPollsRespectGrace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, outage := range []bool{false, true} {
		start := time.Unix(1_800_000_000, 0)
		now := start
		first := true
		poll := func(time.Duration) (verdict, map[string]any, error) {
			if first {
				first = false
				now = now.Add(4 * time.Second)
			}
			if outage {
				return verdict{}, nil, context.DeadlineExceeded
			}
			return verdict{state: "NOT-TRACKED"}, nil, nil
		}
		var out bytes.Buffer
		code := waitLoop(options{timeout: 120, json: true}, target{}, &out, waitServices{
			clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
			poll:  poll, restart: func(context.Context) {},
		})
		want, elapsed := 5, 90*time.Second
		if outage {
			want, elapsed = 2, 60*time.Second
		}
		if code != want || now.Sub(start) != elapsed {
			t.Fatalf("exit=%d elapsed=%v", code, now.Sub(start))
		}
	}
}

func TestWaitProbesAtGraceBoundary(t *testing.T) {
	for _, outage := range []bool{false, true} {
		start := time.Unix(1_800_000_000, 0)
		now := start
		poll := func(time.Duration) (verdict, map[string]any, error) {
			elapsed := now.Sub(start)
			if outage && elapsed < 60*time.Second {
				return verdict{}, nil, context.DeadlineExceeded
			}
			if !outage && elapsed < 90*time.Second {
				return verdict{state: "NOT-TRACKED"}, nil, nil
			}
			return verdict{state: "PASSED"}, nil, nil
		}
		var out bytes.Buffer
		code := waitLoop(options{timeout: 120, json: true}, target{}, &out, waitServices{
			clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
			poll:  poll, restart: func(context.Context) {},
		})
		if code != 0 {
			t.Fatalf("outage=%v exit=%d output=%q", outage, code, out.String())
		}
	}
}

func TestWaitAllowsRecoveryAtEachOutageBoundary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	poll := func(time.Duration) (verdict, map[string]any, error) {
		elapsed := now.Sub(start)
		switch {
		case elapsed < 60*time.Second, elapsed > 60*time.Second && elapsed < 123*time.Second:
			return verdict{}, nil, context.DeadlineExceeded
		case elapsed == 60*time.Second:
			return verdict{state: "RUNNING"}, nil, nil
		default:
			return verdict{state: "PASSED"}, nil, nil
		}
	}
	var out bytes.Buffer
	code := waitLoop(options{timeout: 180, json: true}, target{}, &out, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll:  poll, restart: func(context.Context) {},
	})
	if code != 0 {
		t.Fatalf("exit=%d elapsed=%v output=%q", code, now.Sub(start), out.String())
	}
}

func TestWaitGraceUsesCommandStart(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	now := start.Add(time.Second)
	var out bytes.Buffer
	code := waitLoop(options{timeout: 90, waitStarted: start, json: true}, target{}, &out, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll: func(time.Duration) (verdict, map[string]any, error) {
			return verdict{state: "NOT-TRACKED"}, nil, nil
		}, restart: func(context.Context) {},
	})
	if code != 5 || now.Sub(start) != 90*time.Second {
		t.Fatalf("exit=%d elapsed=%v output=%q", code, now.Sub(start), out.String())
	}
}

func TestWaitReadsSlowJobsAndOwnerRequests(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := waitPoller{
		clock:  func() time.Time { return now },
		target: target{repository: "owner/repo", head: testHead},
		jobs: func(budget time.Duration) (map[string]any, error) {
			now = now.Add(4 * time.Second)
			return map[string]any{"recent": []any{map[string]any{
				"repository": "owner/repo", "headSha": testHead, "status": "failed",
			}}}, nil
		},
		requests: func(_ map[string]any, budget time.Duration) ([]any, error) {
			if budget < 2*time.Second {
				t.Fatalf("owner request budget=%v", budget)
			}
			now = now.Add(2 * time.Second)
			return []any{}, nil
		},
	}
	v, _, err := p.poll(30 * time.Second)
	if err != nil || v.state != "FAILED" {
		t.Fatalf("verdict=%#v error=%v", v, err)
	}
}
