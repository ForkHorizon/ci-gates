// Tests the hooks when the marker folder cannot be written: a verdict or owner request still shows once.
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// blockShownDir puts a file where the marker folder belongs, so no marker can be written.
func blockShownDir(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(shownDir()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shownDir(), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestUnwritableMarkerShowsFinalVerdictOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(answerAlways(jobState("FAILED", 5)))
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, _ := stopOnce(t, f); !strings.HasPrefix(reason, "CI Scope: FAILED") {
		t.Fatalf("hidden: %q", reason)
	}
	if again, _ := stopOnce(t, f); again != "" {
		t.Fatalf("shown twice: %q", again)
	}
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, repoTarget("/r", f.now()), f.env(), &errOut, false); code != 0 {
		t.Fatalf("no target, yet the waiter woke: %d", code) // the target is gone: superseded
	}
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if code := waitForVerdict(sid, repoTarget("/r", f.now()), f.env(), &errOut, false); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: FAILED") {
		t.Fatalf("waiter hid it: %d %q", code, errOut.String())
	}
}

func TestUnwritableMarkerShowsOwnerRequestOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(answerAlways(jobState("NEEDS-OWNER", 5)))
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "approve request #42") {
		t.Fatalf("owner request hidden: %q", reason)
	}
	if again, reply := stopOnce(t, f); reply != nil {
		t.Fatalf("a kept target would block at every stop: %q", again)
	}
}

func TestReadOnlyMarkerFolderDoesNotHideVerdict(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(shownDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shownDir(), 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shownDir(), 0700) })
	if got := claimVerdict(jobState("FAILED", 5)); got != claimFailed {
		t.Fatalf("an unwritable marker counted as %d, not claimFailed", got)
	}
}

func TestUnwritableMarkerWaiterFirstThenStopShowsOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(answerAlways(jobState("FAILED", 5)))
	code, text := waiterRun(t, f)
	if code != 2 || !strings.HasPrefix(text, "CI Scope: FAILED") {
		t.Fatalf("waiter: code=%d text=%q", code, text)
	}
	if again, _ := stopOnce(t, f); again != "" {
		t.Fatalf("stop showed it again: %q", again)
	}
}

func TestUnwritableMarkerWaiterLeavesOwnerRequest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	if code, text := waiterRun(t, newFakeHook(answerAlways(jobState("NEEDS-OWNER", 5)))); code != 0 || text != "" {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func TestUnwritableMarkerStopSilentWhenWaiterRemovedTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(func(time.Time, int) (verdict, error) {
		if _, err := dropTarget(sid, repoTarget("/r", time.Unix(1_800_000_000, 0))); err != nil { // the waiter shows it
			t.Error(err)
		}
		return jobState("PASSED", 5), nil
	})
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, reply := stopOnce(t, f); reply != nil {
		t.Fatalf("shown by both: %q", reason)
	}
}

func TestUnwritableMarkerRefreshDuringStopShowsOnceLater(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	refreshed := false
	f := newFakeHook(func(now time.Time, _ int) (verdict, error) {
		if !refreshed { // gh pr ready records the head again while this stop runs
			refreshed = true
			again := repoTarget("/r", now.Add(time.Second))
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, again) }); err != nil {
				t.Error(err)
			}
		}
		return jobState("PASSED", 5), nil
	})
	sessionWith(t, sid, repoTarget("/r", f.now()))
	first, _ := stopOnce(t, f)
	second, _ := stopOnce(t, f)
	third, _ := stopOnce(t, f)
	if first != "" || !strings.HasPrefix(second, "CI Scope: PASSED") || third != "" {
		t.Fatalf("first=%q second=%q third=%q", first, second, third)
	}
}

func TestUnwritableMarkerOwnerRequestNotRepeatedAfterSameHeadPush(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(answerAlways(jobState("NEEDS-OWNER", 5)))
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if first, _ := stopOnce(t, f); first == "" {
		t.Fatal("owner request hidden")
	}
	again := repoTarget("/r", f.now().Add(time.Minute)) // gh pr ready records the same head
	if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, again) }); err != nil {
		t.Fatal(err)
	}
	if second, _ := stopOnce(t, f); second != "" {
		t.Fatalf("shown again after a same-head push: %q", second)
	}
}

func TestWaiterUnwritableMarkerKeepsOwnerApprovedTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	approved := jobState("FAILED", 5)
	approved.reason, approved.requestID = "owner-approved", 42
	f := newFakeHook(answerAlways(approved))
	if code, _ := waiterRun(t, f); code != 0 || len(readSession(sid)) != 1 {
		t.Fatalf("code=%d session=%+v", code, readSession(sid))
	}
}
