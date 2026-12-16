// Tests the hooks when the marker folder cannot be written: a verdict or owner request still shows once.
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
