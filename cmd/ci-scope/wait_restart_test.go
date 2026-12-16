// Tests the restart-after-120-seconds guard of the wait command.
package main

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"
)

func TestWaitDoesNotRestartBefore120Seconds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	restarts := make(chan struct{}, 10)
	poll := func(time.Duration) (verdict, map[string]any, error) {
		if now.Sub(start) >= 118*time.Second {
			return verdict{state: "PASSED"}, nil, nil
		}
		return verdict{state: "AGENT-OFFLINE"}, nil, nil
	}
	code := waitLoop(options{timeout: 150, json: true}, target{}, &bytes.Buffer{}, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll:  poll, restart: func(context.Context) { restarts <- struct{}{} },
	})
	if code != 0 || len(restarts) != 0 {
		t.Fatalf("exit=%d restarts=%d", code, len(restarts))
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
