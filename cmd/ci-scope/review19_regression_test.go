// Regression from review round 19: an outage just before the 90 s window keeps a known NOT-TRACKED.
package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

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
