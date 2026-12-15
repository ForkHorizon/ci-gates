// Regressions from review round 12: restart guards pinned by tests (server clock, failures in the null wait, 120 s).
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

func doctorRestartCount(t *testing.T, reply func(now, start time.Time) (date time.Time, body string)) (int, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	now := time.Now().UTC().Truncate(time.Second)
	start := now
	oldNow, oldPause, oldLaunch := doctorNow, doctorPause, launchAgentCall
	defer func() { doctorNow, doctorPause, launchAgentCall = oldNow, oldPause, oldLaunch }()
	doctorNow = func() time.Time { return now }
	doctorPause = func(_ context.Context, d time.Duration) bool { now = now.Add(d); return true }
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		date, body := reply(now, start)
		w.Header().Set("Date", date.Format(http.TimeFormat))
		_, _ = fmt.Fprint(w, body)
	}))
	defer ts.Close()
	restarts := 0
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		if op == "kickstart" {
			restarts++
		}
		return true, "running", ts.URL
	}
	var out bytes.Buffer
	_ = doctor(server{base: ts.URL}, nil, options{restartAgent: true}, &out, nil)
	return restarts, out.String()
}

func TestDoctorJudgesAgeByServerDate(t *testing.T) {
	// The Mac clock runs 10 minutes ahead; by the server's clock the agent was seen 10 s ago.
	got, out := doctorRestartCount(t, func(now, _ time.Time) (time.Time, string) {
		server := now.Add(-10 * time.Minute)
		return server, fmt.Sprintf(`{"recent":[],"agentSeenAt":%d}`, server.Add(-10*time.Second).UnixMilli())
	})
	// Both layers judge by the server's clock: the first decision and the fresh check before kickstart.
	if got != 0 || !strings.Contains(out, "agentSeenAt: 10s ago") || !strings.Contains(out, "the agent is alive (heard from within 120s)") {
		t.Fatalf("restarts=%d output=%q", got, out)
	}
	ahead := time.Now().Add(-10 * time.Minute)
	reply := map[string]any{"_date": ahead.UTC().Format(http.TimeFormat), "agentSeenAt": ahead.Add(-10 * time.Second).UnixMilli()}
	if aliveAtServerTime(reply) == "" {
		t.Fatal("fresh check judged age by the local clock")
	}
}

func TestDoctorNullWaitRefusesOnServerFailure(t *testing.T) {
	got, _ := doctorRestartCount(t, func(now, start time.Time) (time.Time, string) {
		if d := now.Sub(start); d >= 20*time.Second && d < 23*time.Second {
			return now, `{"recent":[],"agentSeenAt":null,"unavailable":true}`
		}
		return now, `{"recent":[],"agentSeenAt":null}`
	})
	if got != 0 {
		t.Fatal("restarted although the server was unavailable during the 45 s wait")
	}
}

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
