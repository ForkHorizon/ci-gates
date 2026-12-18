// Tests the restart-after-120-seconds guard of the wait command.
package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestWaitDoesNotRestartBefore120Seconds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	restarts := make(chan struct{}, 10)
	poll := func(time.Duration) (core.Verdict, map[string]any, error) {
		if now.Sub(start) >= 118*time.Second {
			return core.Verdict{State: "PASSED"}, nil, nil
		}
		return core.Verdict{State: "AGENT-OFFLINE"}, nil, nil
	}
	code := waitLoop(core.Options{Timeout: 150, JSON: true}, core.Target{}, &bytes.Buffer{}, waitServices{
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

func TestRestartWorkerJoinsBeforeExit(t *testing.T) {
	var worker restartWorker
	started, release, joined := make(chan struct{}), make(chan struct{}), make(chan struct{})
	worker.start(context.Background(), func(context.Context) {
		close(started)
		<-release
	})
	<-started
	go func() {
		worker.join()
		close(joined)
	}()
	select {
	case <-joined:
		close(release)
		t.Fatal("join returned while restart was still running")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Fatal("restart worker did not finish")
	}
}

func TestWaitGraceAtDeadlineAndSlowRecovery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout float64
		slow    bool
		want    int
	}{
		{"missing at grace", 90, false, 5}, {"outage crosses grace", 90, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			start := time.Unix(1_800_000_000, 0)
			now := start
			poll := func(time.Duration) (core.Verdict, map[string]any, error) {
				if tc.slow {
					if now.Sub(start) >= 56*time.Second {
						now = now.Add(4 * time.Second)
						return core.Verdict{State: "PASSED"}, nil, nil
					}
					now = now.Add(4 * time.Second)
					return core.Verdict{}, nil, context.DeadlineExceeded
				}
				return core.Verdict{State: "NOT-TRACKED"}, nil, nil
			}
			var out bytes.Buffer
			code := waitLoop(core.Options{Timeout: tc.timeout}, core.Target{}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
			if code != tc.want {
				t.Fatalf("exit=%d elapsed=%v output=%q", code, now.Sub(start), out.String())
			}
			if !tc.slow && strings.Count(out.String(), "CI Scope: NOT-TRACKED") != 1 {
				t.Fatalf("duplicate output=%q", out.String())
			}
		})
	}
}
