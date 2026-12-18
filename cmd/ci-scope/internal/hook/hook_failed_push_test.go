// Tests the hooks after a failed push: the earlier check is restored, shown once or dropped.
package hook

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// failedPush: the older head's check runs, the newer head never reached the remote and has no job.
func failedPush(t *testing.T, pushedAgo time.Duration) (*fakeHook, sessionTarget, sessionTarget) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	older := repoTarget("/repos/CI Scope Swift", f.now().Add(-time.Hour))
	newer := onBranch(repoTarget("/repos/CI Scope Swift", f.now().Add(-pushedAgo)), "", strings.Repeat("e", 40))
	f.heads = map[string]core.Verdict{older.Head: jobState("RUNNING", 3), newer.Head: {State: "NOT-TRACKED"}}
	f.unpushed = map[string]bool{newer.Head: true}
	sessionWith(t, sid, older)
	if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, newer) }); err != nil {
		t.Fatal(err)
	}
	return f, older, newer
}

func TestFailedPushStopRestoresAndBlocksForRunningCheck(t *testing.T) {
	for _, ago := range []time.Duration{10 * time.Second, 2 * notTrackedGrace} {
		f, older, _ := failedPush(t, ago)
		if reason, _ := stopOnce(t, f); !strings.Contains(reason, "still running") || !strings.Contains(reason, older.Head) {
			t.Fatalf("%s: no block for the restored check: %q", ago, reason)
		}
		if got := readSession(sid); len(got) != 1 || got[0].Head != older.Head || got[0].PushedAt != older.PushedAt || got[0].Blocks != 1 {
			t.Fatalf("%s: older check not restored with its block: %+v", ago, got)
		}
	}
}

func TestFailedPushWaiterKeepsWaitingForRestoredCheck(t *testing.T) {
	for _, ago := range []time.Duration{0, 2 * notTrackedGrace} {
		f, older, newer := failedPush(t, ago)
		f.answer = func(time.Time, int) (core.Verdict, error) { return jobState("PASSED", 5), nil }
		f.onSleep = func(time.Duration) { delete(f.heads, older.Head) } // the older check finishes after one poll
		var errOut bytes.Buffer
		if code := waitForVerdict(sid, newer, f.env(), &errOut, false); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: PASSED") {
			t.Fatalf("%s: code=%d text=%q", ago, code, errOut.String())
		}
	}
}

func TestFailedPushWithoutEarlierCheckIsDropped(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	f.isPushed = false
	sessionWith(t, sid, repoTarget("/r", f.now().Add(-2*notTrackedGrace)))
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 0 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}

func TestFailedPushRestoredCheckAlreadyFinishedIsShownOnce(t *testing.T) {
	f, older, _ := failedPush(t, 10*time.Second)
	f.heads[older.Head] = jobState("FAILED", 5)
	if reason, _ := stopOnce(t, f); !strings.HasPrefix(reason, "CI Scope: FAILED") || len(readSession(sid)) != 0 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}

func TestPushedHeadWithoutJobAfterWindowGoesWithoutRestore(t *testing.T) {
	f, _, _ := failedPush(t, 2*notTrackedGrace)
	f.unpushed = nil // the newer head is on the remote: the older check was really replaced
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 0 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}

// failedTwice: A's check runs; B and C were recorded by two failed pushes in a row.
func failedTwice(t *testing.T) (*fakeHook, sessionTarget, sessionTarget) {
	t.Helper()
	f, older, _ := failedPush(t, 20*time.Second)
	c := onBranch(repoTarget("/repos/CI Scope Swift", f.now().Add(-10*time.Second)), "", strings.Repeat("c", 40))
	f.heads[c.Head], f.unpushed[c.Head] = core.Verdict{State: "NOT-TRACKED"}, true
	if err := updateSession(sid, func(cur []sessionTarget) []sessionTarget { return recordTarget(cur, c) }); err != nil {
		t.Fatal(err)
	}
	return f, older, c
}

func TestTwoFailedPushesStopBlocksForRunningCheck(t *testing.T) {
	f, older, _ := failedTwice(t)
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "still running") || !strings.Contains(reason, older.Head) {
		t.Fatalf("no block for the running check: %q", reason)
	}
	if got := readSession(sid); len(got) != 1 || got[0].Head != older.Head || got[0].Blocks != 1 {
		t.Fatalf("running check not restored: %+v", got)
	}
}

func TestTwoFailedPushesWaiterWaitsForRunningCheck(t *testing.T) {
	f, older, c := failedTwice(t)
	f.answer = func(time.Time, int) (core.Verdict, error) { return jobState("PASSED", 5), nil }
	polls := 0
	f.onSleep = func(time.Duration) {
		if polls++; polls == 3 {
			delete(f.heads, older.Head) // A finishes once the waiter got back to it
		}
	}
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, c, f.env(), &errOut, false); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q", code, errOut.String())
	}
}
