// Tests that doctor reports a paused agent as healthy and never restarts it.
package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

type pausedRun struct {
	code, restarts int
	out            string
}

// runPausedDoctor repeats a run that a stalled machine cut short: doctor gives its own server reads 1 to 5 real seconds.
func runPausedDoctor(t *testing.T, opts core.Options, reply func(call int, now time.Time) string) pausedRun {
	t.Helper()
	return runDoctorWithLaunchd(t, "running", opts, reply)
}

func runDoctorWithLaunchd(t *testing.T, launchd string, opts core.Options, reply func(call int, now time.Time) string) pausedRun {
	t.Helper()
	run := pausedRun{}
	for range 20 {
		run = runDoctorOnce(t, launchd, opts, reply)
		if !strings.Contains(run.out, "could not confirm") && !strings.Contains(run.out, "fresh health check failed") && !strings.Contains(run.out, "became stale") {
			break
		}
	}
	return run
}

// runDoctorOnce answers call n of the jobs request with reply(n), on a clock that the 45 s grace wait moves.
func runDoctorOnce(t *testing.T, launchd string, opts core.Options, reply func(call int, now time.Time) string) pausedRun {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	now, calls := time.Now().UTC().Truncate(time.Second), 0
	oldNow, oldPause, oldLaunch := doctorNow, doctorPause, launchAgentCall
	defer func() { doctorNow, doctorPause, launchAgentCall = oldNow, oldPause, oldLaunch }()
	doctorNow = func() time.Time { return now }
	doctorPause = func(_ context.Context, d time.Duration) bool { now = now.Add(d); return true }
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Date", now.Format(http.TimeFormat))
		_, _ = fmt.Fprint(w, reply(calls, now))
	}))
	defer ts.Close()
	run := pausedRun{}
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		if op == "kickstart" {
			run.restarts++
		}
		return launchd != "not installed or unavailable", launchd, ts.URL
	}
	var out bytes.Buffer
	run.code = Doctor(core.Server{Base: ts.URL}, nil, opts, &out, nil)
	run.out = out.String()
	return run
}

func pausedReply(now time.Time, seen, reason string) string {
	return fmt.Sprintf(`{"recent":[],"agentSeenAt":%s,"agentPause":{"reason":%q,"since":%d}}`, seen, reason, now.Add(-10*time.Minute).UnixMilli())
}

func silentSince(now time.Time) string { return fmt.Sprint(now.Add(-9 * time.Minute).UnixMilli()) }

func TestDoctorReportsAPausedAgent(t *testing.T) {
	for reason, text := range map[string]string{"lid-closed": "the lid is closed", "battery": "the battery is below its threshold", "heat": "it is too hot", "sleep": "it went to sleep"} {
		for _, restart := range []bool{false, true} {
			run := runPausedDoctor(t, core.Options{RestartAgent: restart}, func(_ int, now time.Time) string { return pausedReply(now, silentSince(now), reason) })
			want := "CI Scope: PASSED — the agent is paused by the Mac (" + text + ") since 10m00s; last contact 9m00s ago; launchd: running"
			if restart {
				want += "; not restarting: the Mac paused the agent on purpose"
			}
			if run.code != 0 || run.restarts != 0 || !strings.HasPrefix(run.out, want+"\n") || !strings.Contains(run.out, "\nnext: nothing to do: ") {
				t.Errorf("%s restart=%v: %+v", reason, restart, run)
			}
		}
	}
}

func TestDoctorPauseWithoutContact(t *testing.T) {
	run := runPausedDoctor(t, core.Options{RestartAgent: true}, func(_ int, now time.Time) string { return pausedReply(now, "null", "heat") })
	if run.code != 0 || run.restarts != 0 || !strings.Contains(run.out, "since 10m00s; no contact reported; ") {
		t.Fatalf("%+v", run)
	}
}

func TestDoctorSeesAPauseThatStartsBeforeTheRestart(t *testing.T) {
	never := func(time.Time) string { return "null" }
	justNow := func(now time.Time) string { return fmt.Sprint(now.UnixMilli()) }
	for name, tc := range map[string]struct {
		before, after func(time.Time) string // the last contact before and after the pause is reported
		pausedAt      int
	}{"fresh check": {silentSince, silentSince, 2}, "45 s grace": {never, justNow, 5}} {
		run := runPausedDoctor(t, core.Options{RestartAgent: true}, func(call int, now time.Time) string {
			if call >= tc.pausedAt {
				return pausedReply(now, tc.after(now), "lid-closed")
			}
			return fmt.Sprintf(`{"recent":[],"agentSeenAt":%s,"agentPause":null}`, tc.before(now))
		})
		if run.code != 0 || run.restarts != 0 || !strings.Contains(run.out, pausedRefusal+" (the lid is closed)\n") || !strings.Contains(run.out, "\nnext: nothing to do: the check goes on by itself when the Mac can work again\n") {
			t.Errorf("%s: %+v", name, run)
		}
	}
}

func TestDoctorWithoutAValidPause(t *testing.T) {
	for _, pause := range []string{"", `,"agentPause":null`, `,"agentPause":"heat"`, `,"agentPause":{"reason":"bored","since":1}`} {
		reply := func(_ int, now time.Time) string {
			return fmt.Sprintf(`{"recent":[],"agentSeenAt":%s%s}`, silentSince(now), pause)
		}
		if run := runPausedDoctor(t, core.Options{}, reply); run.code != 3 || !strings.HasPrefix(run.out, "CI Scope: AGENT-OFFLINE — agentSeenAt: 9m00s ago; launchd: running\n") {
			t.Errorf("%q: %+v", pause, run)
		}
		if run := runPausedDoctor(t, core.Options{RestartAgent: true}, reply); run.code != 0 || run.restarts != 1 {
			t.Errorf("%q with --restart-agent: %+v", pause, run)
		}
	}
}

func TestDoctorJSONCarriesThePause(t *testing.T) {
	for reply, reason := range map[string]any{`,"agentPause":{"reason":"heat","since":5}`: "heat", "": nil} {
		run := runPausedDoctor(t, core.Options{JSON: true}, func(_ int, now time.Time) string {
			return fmt.Sprintf(`{"recent":[],"agentSeenAt":%s%s}`, silentSince(now), reply)
		})
		var payload map[string]any
		if err := json.Unmarshal([]byte(run.out), &payload); err != nil {
			t.Fatal(err)
		}
		value, present := payload["agentPause"]
		pause, _ := value.(map[string]any)
		if !present || pause["reason"] != reason {
			t.Errorf("%q: %s", reply, run.out)
		}
	}
}
