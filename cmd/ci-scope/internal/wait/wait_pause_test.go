// Tests that wait never restarts an agent the Mac paused, and that it shows the reason.
package wait

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

const pausedHead = "0123456789abcdef0123456789abcdef01234567"

// waitWithPause waits on a queued job whose agent is silent; pause gives the reply's agentPause at each moment.
func waitWithPause(t *testing.T, timeout float64, pause func(time.Duration) any) (int, []time.Duration, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	target := core.Target{Repository: "owner/repo", Head: pausedHead}
	start := time.Unix(1_800_000_000, 0)
	now := start
	job := map[string]any{"repository": "owner/repo", "headSha": pausedHead, "status": "queued"}
	poll := func(time.Duration) (core.Verdict, map[string]any, error) {
		reply := map[string]any{"recent": []any{job}, "agentSeenAt": start.Add(-10 * time.Minute).UnixMilli(), "agentPause": pause(now.Sub(start))}
		return core.Classify(reply, target, now.UnixMilli(), nil), reply, nil
	}
	restarts := []time.Duration{}
	var out bytes.Buffer
	code := waitLoop(core.Options{Timeout: timeout}, target, &out, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll:  poll, restart: func(context.Context) { restarts = append(restarts, now.Sub(start)) },
	})
	return code, restarts, out.String()
}

func pausedFor(reason string) map[string]any {
	return map[string]any{"reason": reason, "since": time.Unix(1_800_000_000, 0).UnixMilli()}
}

func TestWaitNeverRestartsAPausedAgent(t *testing.T) {
	for _, reason := range []string{"lid-closed", "battery", "heat", "sleep"} {
		code, restarts, out := waitWithPause(t, 600, func(time.Duration) any { return pausedFor(reason) })
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if code != 3 || len(restarts) != 0 || len(lines) != 3 {
			t.Fatalf("%s: exit=%d restarts=%v output=%q", reason, code, restarts, out)
		}
		if !strings.HasPrefix(lines[0], "CI Scope: QUEUED — waiting for the Mac: ") ||
			!strings.HasSuffix(lines[1], "; timed out waiting for the check") || !strings.Contains(lines[1], "waiting for the Mac: ") ||
			!strings.HasPrefix(lines[2], "next: the Mac paused CI Scope (") {
			t.Fatalf("%s: output=%q", reason, out)
		}
	}
}

func TestWaitRestartsASilentAgentAfterThePause(t *testing.T) {
	_, restarts, out := waitWithPause(t, 900, func(passed time.Duration) any {
		if passed < 10*time.Minute {
			return pausedFor("lid-closed")
		}
		return nil
	})
	if len(restarts) != 1 || restarts[0] <= 12*time.Minute || restarts[0] > 12*time.Minute+10*time.Second {
		t.Fatalf("restarts=%v output=%q", restarts, out)
	}
}

func TestWaitShowsAnotherPauseReason(t *testing.T) {
	_, _, out := waitWithPause(t, 60, func(passed time.Duration) any {
		if passed < 30*time.Second {
			return pausedFor("lid-closed")
		}
		return pausedFor("heat")
	})
	if strings.Count(out, "waiting for the Mac: the lid is closed") != 1 || !strings.Contains(out, "waiting for the Mac: it is too hot since 30s\n") {
		t.Fatalf("output=%q", out)
	}
}
