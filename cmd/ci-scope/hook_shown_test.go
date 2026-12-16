// Tests whether a job already shown is older or newer than the push.
package main

import (
	"strings"
	"testing"
	"time"
)

func TestShownJobOlderThanPushWaitsForNewJob(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	old := jobState("PASSED", 5)
	old.job["createdAt"] = float64(f.now().Add(-time.Hour).UnixMilli())
	markShown(target{}, old)
	newer := jobState("FAILED", 9)
	newer.job["id"] = strings.Replace(newer.job["id"].(string), "~7~", "~8~", 1) // a second pull request
	newer.job["createdAt"] = float64(f.now().Add(time.Minute).UnixMilli())
	f.answer = func(now time.Time, calls int) (verdict, error) {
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
	shown.job["createdAt"] = float64(f.now().Add(time.Second).UnixMilli())
	markShown(target{}, shown)
	f.answer = answerAlways(shown)
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 0 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}
