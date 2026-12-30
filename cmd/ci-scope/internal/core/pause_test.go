// Tests how a queued check is classified while the Mac is paused, after it gave the check back, and without a valid pause.
package core

import (
	"fmt"
	"testing"
)

const pauseNow = int64(1_800_000_000_000)

func pauseReply(job map[string]any, extra map[string]any) map[string]any {
	job["repository"], job["headSha"] = "owner/repo", testHead
	reply := map[string]any{"recent": []any{job}, "queued": 2.0, "active": 1.0, "agentSeenAt": float64(pauseNow - 600_000)}
	for key, value := range extra {
		reply[key] = value
	}
	return reply
}

func classifyPause(job, extra map[string]any) Verdict {
	return Classify(pauseReply(job, extra), Target{Repository: "owner/repo", Head: testHead}, pauseNow, nil)
}

var pauseReasons = map[string]string{
	"lid-closed": "the lid is closed", "battery": "the battery is below its threshold",
	"heat": "it is too hot", "sleep": "it went to sleep",
}

var contactCases = []struct {
	name   string
	seen   any
	silent string // the age in the AGENT-OFFLINE detail; empty while the contact is fresh
}{
	{"fresh", float64(pauseNow - 10_000), ""}, {"limit", float64(pauseNow - 120_000), ""},
	{"121 s", float64(pauseNow - 121_000), "for 2m01s"}, {"null", nil, "since the server restarted"},
}

func eachQueuedJob(run func(name, waiting string, returns int, job map[string]any)) {
	for _, waiting := range []string{"", "lid-closed", "battery", "heat", "sleep"} {
		for _, returns := range []int{0, 1, 2} {
			job := map[string]any{"status": "queued", "returns": float64(returns)}
			if waiting != "" {
				job["waitingFor"] = waiting
				job["lastReturn"] = map[string]any{"reason": waiting, "at": float64(pauseNow - 300_000)}
			}
			run(fmt.Sprintf("waitingFor %q returns %d", waiting, returns), waiting, returns, job)
		}
	}
}

func TestQueuedJobWaitsForAPausedMac(t *testing.T) {
	suffix := []string{"", "; this check was paused there 1 time", "; this check was paused there 2 times"}
	for reason, text := range pauseReasons {
		for _, contact := range contactCases {
			eachQueuedJob(func(name, _ string, returns int, job map[string]any) {
				v := classifyPause(job, map[string]any{"agentSeenAt": contact.seen,
					"agentPause": map[string]any{"reason": reason, "since": float64(pauseNow - 600_000)}})
				want := "waiting for the Mac: " + text + " since 10m00s" + suffix[returns]
				if v.State != "QUEUED" || v.Detail != want || v.Paused != text {
					t.Errorf("%s, contact %s, %s: %s — %s", reason, contact.name, name, v.State, v.Detail)
				}
			})
		}
	}
}

func TestQueuedJobWithoutAPause(t *testing.T) {
	for label, extra := range map[string]map[string]any{"null": {"agentPause": nil}, "old server": {}} {
		for _, contact := range contactCases {
			extra["agentSeenAt"] = contact.seen
			eachQueuedJob(func(name, waiting string, _ int, job map[string]any) {
				state, want := "QUEUED", "2 jobs queued, 1 running on the Mac"
				if contact.silent != "" {
					state, want = "AGENT-OFFLINE", "queued, but the Mac agent has not been heard from "+contact.silent
				} else if waiting != "" {
					want = "given back by the Mac (" + pauseReasons[waiting] + ") 5m00s ago, waiting to run again"
				}
				if v := classifyPause(job, extra); v.State != state || v.Detail != want || v.Paused != "" {
					t.Errorf("%s, contact %s, %s: %s — %s", label, contact.name, name, v.State, v.Detail)
				}
			})
		}
	}
}

func TestMalformedPauseNeverHidesADeadAgent(t *testing.T) {
	since := float64(pauseNow - 1000)
	for name, pause := range map[string]any{
		"string": "lid-closed", "number": 5.0, "true": true, "list": []any{"heat"}, "empty": map[string]any{},
		"no reason": map[string]any{"since": since}, "unknown reason": map[string]any{"reason": "bored", "since": since},
		"reason not text": map[string]any{"reason": 1.0, "since": since}, "no since": map[string]any{"reason": "heat"},
		"since text": map[string]any{"reason": "heat", "since": "1"}, "since fraction": map[string]any{"reason": "heat", "since": 1.5},
		"since null": map[string]any{"reason": "heat", "since": nil}, "since negative": map[string]any{"reason": "heat", "since": -1.0},
		"since zero": map[string]any{"reason": "heat", "since": 0.0},
	} {
		if v := classifyPause(map[string]any{"status": "queued"}, map[string]any{"agentPause": pause}); v.State != "AGENT-OFFLINE" {
			t.Errorf("%s: %s — %s", name, v.State, v.Detail)
		}
	}
}

func TestMalformedReturnFieldsAreIgnored(t *testing.T) {
	fresh := map[string]any{"agentSeenAt": float64(pauseNow)}
	v := classifyPause(map[string]any{"status": "queued", "waitingFor": "bored", "returns": "2"}, fresh)
	if v.Detail != "2 jobs queued, 1 running on the Mac" {
		t.Errorf("unknown waitingFor: %s", v.Detail)
	}
	v = classifyPause(map[string]any{"status": "queued", "waitingFor": "heat", "lastReturn": "x"}, fresh)
	if v.Detail != "given back by the Mac (it is too hot), waiting to run again" {
		t.Errorf("bad lastReturn: %s", v.Detail)
	}
}

func TestPauseDoesNotChangeOtherStates(t *testing.T) {
	pause := map[string]any{"agentPause": map[string]any{"reason": "heat", "since": float64(pauseNow)}}
	for status, state := range map[string]string{"running": "RUNNING", "leased": "RUNNING", "succeeded": "PASSED", "failed": "FAILED", "cancelled": "CANCELLED"} {
		if v := classifyPause(map[string]any{"status": status}, pause); v.State != state || v.Paused != "" {
			t.Errorf("%s: %s paused %q", status, v.State, v.Paused)
		}
	}
}
