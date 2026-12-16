// Regressions from hook review round 1: refreshed pushes, git timeouts, owner resets and the lock wait.
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaiterGraceFollowsTheLatestPushOfTheHead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(func(now time.Time, calls int) (verdict, error) {
		if calls == 28 { // about 84 s in: gh pr create records the same head again
			refreshed := repoTarget("/repos/CI Scope Swift", now)
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, refreshed) }); err != nil {
				t.Error(err)
			}
		}
		if calls < 45 {
			return verdict{state: "NOT-TRACKED"}, nil
		}
		return jobState("PASSED", 4), nil
	})
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q session=%+v", code, text, readSession(sid))
	}
}

func TestStopKeepsTargetWhenGitGivesNoAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(verdict{state: "NOT-TRACKED"}))
	f.pushedUnknown = true
	sessionWith(t, sid, repoTarget("/r", f.now()))
	f.advance(10 * time.Second)
	if reason, reply := stopOnce(t, f); reply != nil || len(readSession(sid)) != 1 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}

func TestWaiterKeepsTargetWhenGitGivesNoAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("PASSED", 3)))
	f.pushedUnknown = true
	if code, _ := waiterRun(t, f); code != 2 || len(readSession(sid)) != 1 {
		t.Fatalf("code=%d session=%+v", code, readSession(sid))
	}
}

func TestStopResetsBlocksWhenOwnerRequestWasShownElsewhere(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	owner := jobState("NEEDS-OWNER", 5)
	markShown(target{}, owner) // the agent's own ci-scope wait printed it
	f := newFakeHook(answerAlways(owner))
	st := repoTarget("/r", f.now())
	st.Blocks = 9
	sessionWith(t, sid, st)
	if reason, reply := stopOnce(t, f); reply != nil || readSession(sid)[0].Blocks != 0 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}

func TestStopKeepsTargetWhenApprovedRerunHasNotStarted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	approved := jobState("FAILED", 5)
	approved.reason, approved.requestID = "owner-approved", 42
	f := newFakeHook(answerAlways(approved))
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "approved request #42") || len(readSession(sid)) != 1 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}

func TestStopWithBusySessionLockStaysWithinBudget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("RUNNING", 5)))
	sessionWith(t, sid, repoTarget("/r", f.now()))
	lock, err := lockFile(filepath.Join(sessionsDir(), ".lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	started := time.Now()
	var out bytes.Buffer
	runHookStop(hookInput{sessionID: sid}, f.env(), &out)
	if took := time.Since(started); took > 2*time.Second || out.Len() != 0 {
		t.Fatalf("took %s out=%q: a block that cannot be counted must not be shown", took, out.String())
	}
	if _, err := os.Stat(filepath.Join(sessionsDir(), sid+".json")); err != nil {
		t.Fatal(err)
	}
}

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

func TestWaiterKeepsWaitingForTargetRefreshedDuringThePoll(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	refreshed := false
	f := newFakeHook(func(now time.Time, calls int) (verdict, error) {
		if !refreshed && now.Sub(start) >= notTrackedGrace { // gh pr create records the head while this poll runs
			refreshed = true
			again := repoTarget("/repos/CI Scope Swift", now.Add(time.Millisecond))
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, again) }); err != nil {
				t.Error(err)
			}
		}
		return verdict{state: "NOT-TRACKED"}, nil
	})
	code, _ := waiterRun(t, f)
	if elapsed := f.now().Sub(start); code != 0 || len(readSession(sid)) != 0 || elapsed < 2*notTrackedGrace || elapsed > 2*notTrackedGrace+5*time.Second {
		t.Fatalf("code=%d elapsed=%s session=%+v", code, elapsed, readSession(sid))
	}
}

func TestPushedFailedCommandWithoutPushDropsTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), false)
	in, ok := parseHookInput([]byte(`{"hook_event_name":"PostToolUseFailure","session_id":"` + sid + `","cwd":` + mustJSON(root) + `,"tool_name":"Bash","tool_input":{"command":"git push"},"error":"Exit code 128"}`))
	if !ok {
		t.Fatal("input")
	}
	f := newFakeHook(answerAlways(verdict{state: "NOT-TRACKED"}))
	env := f.env()
	env.pushed = liveHookEnv(t.Context()).pushed // real git: the commit is not on the remote
	if code := runHookPushed("claude", false, in, env, &bytes.Buffer{}); code != 0 || len(readSession(sid)) != 0 {
		t.Fatalf("code=%d session=%+v", code, readSession(sid))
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
