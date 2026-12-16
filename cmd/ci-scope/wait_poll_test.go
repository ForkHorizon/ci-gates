// Tests the wait polling loop: clipped lines and the not-tracked boundary probe.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
