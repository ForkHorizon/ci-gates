// Regressions from hook review round 5: single-branch clones, branches side by side, failed pushes, new jobs.
package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHeadOnRemoteInSingleBranchClone(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	root, _ := pushedRepo(t, t.TempDir(), true)
	runGit(t, root, "config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	runGit(t, root, "checkout", "-q", "-b", "feat")
	runGit(t, root, "commit", "-q", "--allow-empty", "-m", "two")
	runGit(t, root, "push", "-q", "-u", "origin", "feat")
	if pushed, known := headOnRemote(t.Context(), root, runGit(t, root, "rev-parse", "HEAD")); !pushed || !known {
		t.Fatalf("pushed=%v known=%v", pushed, known)
	}
	if pushed := isPushed(target{root: root, head: runGit(t, root, "rev-parse", "HEAD")}); pushed == nil || !*pushed {
		t.Fatal("ci-scope wait disagrees with the hooks in a single-branch clone")
	}
	full, _ := pushedRepo(t, t.TempDir(), false) // every branch fetched: an unpushed commit is not on the remote
	if pushed, known := headOnRemote(t.Context(), full, runGit(t, full, "rev-parse", "HEAD")); pushed || !known {
		t.Fatalf("unpushed: pushed=%v known=%v", pushed, known)
	}
}

func TestWaiterAsksServerBeforeGit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(func(_ time.Time, calls int) (verdict, error) {
		if calls < 3 {
			return jobState("RUNNING", 3), nil
		}
		return jobState("PASSED", 5), nil
	})
	f.isPushed = false // git cannot see the push (single-branch clone); the server can
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func onBranch(st sessionTarget, branch, head string) sessionTarget {
	st.Branch, st.Head = branch, head
	return st
}

func TestTwoBranchesOfOneRepositoryAreTrackedSideBySide(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := repoTarget("/r", time.Unix(1_800_000_000, 0))
	a, b := onBranch(base, "feat-a", strings.Repeat("a", 40)), onBranch(base, "feat-b", strings.Repeat("c", 40))
	sessionWith(t, sid, a)
	if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, b) }); err != nil {
		t.Fatal(err)
	}
	if got := readSession(sid); len(got) != 2 || superseded(sid, a) || superseded(sid, b) || targetKey(a) == targetKey(b) {
		t.Fatalf("one branch replaced the other: %+v", got)
	}
}

// failedPush: the older head's check runs, the newer head never reached the remote and has no job.
func failedPush(t *testing.T, pushedAgo time.Duration) (*fakeHook, sessionTarget, sessionTarget) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	older := repoTarget("/repos/CI Scope Swift", f.now().Add(-time.Hour))
	newer := onBranch(repoTarget("/repos/CI Scope Swift", f.now().Add(-pushedAgo)), "", strings.Repeat("e", 40))
	f.heads = map[string]verdict{older.Head: jobState("RUNNING", 3), newer.Head: {state: "NOT-TRACKED"}}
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
		f.answer = func(time.Time, int) (verdict, error) { return jobState("PASSED", 5), nil }
		f.onSleep = func(time.Duration) { delete(f.heads, older.Head) } // the older check finishes after one poll
		var errOut bytes.Buffer
		if code := waitForVerdict(sid, newer, f.env(), &errOut, false); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: PASSED") {
			t.Fatalf("%s: code=%d text=%q", ago, code, errOut.String())
		}
	}
}

func TestFailedPushWithoutEarlierCheckIsDropped(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(verdict{state: "NOT-TRACKED"}))
	f.isPushed = false
	sessionWith(t, sid, repoTarget("/r", f.now().Add(-2*notTrackedGrace)))
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 0 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
}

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

func TestStoredPreviousTargetIsValidated(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sessionWith(t, sid, repoTarget("/r", time.Now()))
	path := filepath.Join(sessionsDir(), sid+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(raw), `"blocks":0`, `"blocks":0,"previous":{"repositoryRoot":"relative","repository":"owner/repo","head":"`+testHead+`"}`, 1)
	if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if got := readSession(sid); len(got) != 1 || got[0].Previous != nil {
		t.Fatalf("invalid previous kept: %+v", got)
	}
}

// slowReader hands over its text only after a delay, like a client that closes stdin late.
type slowReader struct {
	delay time.Duration
	text  *strings.Reader
}

func (r *slowReader) Read(p []byte) (int, error) {
	time.Sleep(r.delay)
	r.delay = 0
	return r.text.Read(p)
}

func TestStopBudgetCountsSlowStdin(t *testing.T) {
	liveHome(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(10 * time.Second):
		case <-r.Context().Done():
		}
	})
	sessionWith(t, sid, repoTarget("/r", time.Now()))
	stdin := &slowReader{delay: 1500 * time.Millisecond, text: strings.NewReader(`{"session_id":"` + sid + `"}`)}
	started := time.Now()
	if code := runHook([]string{"stop"}, stdin, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 || time.Since(started) > stopBudget+500*time.Millisecond {
		t.Fatalf("code=%d took=%s", code, time.Since(started))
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

func TestWaiterKeepsReplacedCheckWhileGitHasNoAnswer(t *testing.T) {
	f, older, newer := failedPush(t, 2*notTrackedGrace)
	f.pushedUnknown = true
	f.answer = func(time.Time, int) (verdict, error) { return jobState("PASSED", 5), nil }
	f.onSleep = func(time.Duration) {
		if f.pushedUnknown {
			f.pushedUnknown = false // git answers at the next poll
			return
		}
		delete(f.heads, older.Head)
	}
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, newer, f.env(), &errOut, false); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q", code, errOut.String())
	}
}
