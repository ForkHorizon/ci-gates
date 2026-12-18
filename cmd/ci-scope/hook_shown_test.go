// Tests whether a job already shown is older or newer than the push.
package main

import (
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestShownJobOlderThanPushWaitsForNewJob(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	old := jobState("PASSED", 5)
	old.Job["createdAt"] = float64(f.now().Add(-time.Hour).UnixMilli())
	core.MarkShown(core.Target{}, old)
	newer := jobState("FAILED", 9)
	newer.Job["id"] = strings.Replace(newer.Job["id"].(string), "~7~", "~8~", 1) // a second pull request
	newer.Job["createdAt"] = float64(f.now().Add(time.Minute).UnixMilli())
	f.answer = func(now time.Time, calls int) (core.Verdict, error) {
		if calls < 5 {
			return old, nil
		}
		return newer, nil
	}
	sessionWith(t, sid, repoTarget("/repos/CI Scope Swift", f.now()))
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 1 {
		t.Fatalf("stop: reason=%q session=%+v", reason, readSession(sid))
	}
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: FAILED") {
		t.Fatalf("code=%d text=%q", code, text)
	}
	f.answer = answerAlways(old)
	f.advance(notTrackedGrace)
	sessionWith(t, sid, repoTarget("/repos/CI Scope Swift", f.now().Add(-notTrackedGrace)))
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 0 {
		t.Fatalf("after 90 s: reason=%q session=%+v", reason, readSession(sid))
	}
}

func TestShownJobNewerThanPushIsDroppedAtOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	shown := jobState("PASSED", 5)
	shown.Job["createdAt"] = float64(f.now().Add(time.Second).UnixMilli())
	core.MarkShown(core.Target{}, shown)
	f.answer = answerAlways(shown)
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 0 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}
