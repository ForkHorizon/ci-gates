// Tests the session file: concurrent writers, corrupt content and the 7-day prune.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestSessionConcurrentWritersLoseNothing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var group sync.WaitGroup
	for i := range 20 {
		group.Add(1)
		go func() {
			defer group.Done()
			st := repoTarget("/r", time.Now())
			st.Repository = fmt.Sprintf("owner/r%d", i)
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, st) }); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	raw, err := os.ReadFile(filepath.Join(sessionsDir(), sid+".json"))
	if err != nil || !json.Valid(raw) || len(readSession(sid)) != 20 {
		t.Fatalf("err=%v valid=%v targets=%d", err, json.Valid(raw), len(readSession(sid)))
	}
}

func TestSessionCorruptFileIsEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(sessionsDir(), 0700); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"{not json", `{"targets":[]}`, `[{"repositoryRoot":"rel","repository":"owner/repo","head":"` + testHead + `"}]`, `[{"repositoryRoot":"/r","repository":"x;rm -rf","head":"` + testHead + `"}]`} {
		if err := os.WriteFile(filepath.Join(sessionsDir(), sid+".json"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if got := readSession(sid); len(got) != 0 {
			t.Fatalf("%q read as %+v", content, got)
		}
		if code := runHookStop(hookInput{sessionID: sid}, newFakeHook(nil).env(), os.Stdout); code != 0 {
			t.Fatal(code)
		}
	}
}

func TestSessionFilesOlderThanSevenDaysAreDeleted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sessionWith(t, "old", repoTarget("/r", time.Now()))
	sessionWith(t, "fresh", repoTarget("/r", time.Now()))
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.WriteFile(filepath.Join(sessionsDir(), "old-0123456789abcdef.wait"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"old.json", "old-0123456789abcdef.wait", ".lock"} {
		if err := os.Chtimes(filepath.Join(sessionsDir(), name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	sessionWith(t, sid, repoTarget("/r", time.Now()))
	if readSession("old") != nil || len(readSession("fresh")) != 1 {
		t.Fatal("prune wrong")
	}
	if _, err := os.Stat(filepath.Join(sessionsDir(), "old-0123456789abcdef.wait")); !os.IsNotExist(err) {
		t.Fatal("old waiter lock kept")
	}
	if _, err := os.Stat(filepath.Join(sessionsDir(), ".lock")); err != nil {
		t.Fatal("the shared lock was pruned:", err)
	}
}

func TestSessionIDCannotEscapeTheFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, id := range []string{"", "..", "../x", "a/b", ".hidden"} {
		if updateSession(id, func(c []sessionTarget) []sessionTarget { return c }) == nil {
			t.Fatalf("%q accepted", id)
		}
	}
}

func TestWaitCommandQuotesRootWithSpace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	got := hookWaitCommand(repoTarget("/repos/CI Scope Swift", time.Now()))
	want := "ci-scope wait --root '/repos/CI Scope Swift' --repository owner/repo --head " + testHead + " (Bash timeout 600000 ms)"
	if got != want {
		t.Fatalf("%q", got)
	}
	evil := repoTarget("/r/$(touch x);'q'", time.Now())
	if got := hookWaitCommand(evil); got != `ci-scope wait --root '/r/$(touch x);'\''q'\''' --repository owner/repo --head `+testHead+" (Bash timeout 600000 ms)" {
		t.Fatalf("%q", got)
	}
}

func TestUnseenJobFromEarlierPushShownAndNewJobFollowed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	old := jobState("PASSED", 5) // pull request 7's job, never shown here
	old.Job["createdAt"] = float64(f.now().Add(-time.Hour).UnixMilli())
	newer := jobState("FAILED", 9) // the job of the pull request this push opened
	newer.Job["id"] = strings.Replace(newer.Job["id"].(string), "~7~", "~8~", 1)
	newer.Job["createdAt"] = float64(f.now().Add(20 * time.Second).UnixMilli())
	f.answer = answerAlways(old)
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "CI Scope: PASSED") || len(readSession(sid)) != 1 {
		t.Fatalf("reason=%q session=%+v", reason, readSession(sid))
	}
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 1 {
		t.Fatalf("shown again: reason=%q session=%+v", reason, readSession(sid))
	}
	f.answer = answerAlways(newer)
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "CI Scope: FAILED") || len(readSession(sid)) != 0 {
		t.Fatalf("new job: reason=%q session=%+v", reason, readSession(sid))
	}
}

func TestOwnJobFinishedBeforeLongCommandEndsIsShownAtOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	own := jobState("FAILED", 5) // git push && a 45 s command: the push is recorded when the command ends
	own.Job["createdAt"] = float64(f.now().Add(-45 * time.Second).UnixMilli())
	f.answer = answerAlways(own)
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "CI Scope: FAILED") || len(readSession(sid)) != 1 {
		t.Fatalf("own verdict hidden or target dropped: %q %+v", reason, readSession(sid))
	}
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 1 {
		t.Fatalf("second stop in the window: %q %+v", reason, readSession(sid))
	}
	f.advance(notTrackedGrace) // the window ends: the target goes quietly
	if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 0 {
		t.Fatalf("after the window: reason=%q session=%+v", reason, readSession(sid))
	}
}

func TestWaiterGraceFollowsTheLatestPushOfTheHead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(func(now time.Time, calls int) (core.Verdict, error) {
		if calls == 28 { // about 84 s in: gh pr create records the same head again
			refreshed := repoTarget("/repos/CI Scope Swift", now)
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, refreshed) }); err != nil {
				t.Error(err)
			}
		}
		if calls < 45 {
			return core.Verdict{State: "NOT-TRACKED"}, nil
		}
		return jobState("PASSED", 4), nil
	})
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q session=%+v", code, text, readSession(sid))
	}
}

func TestStopKeepsTargetWhenGitGivesNoAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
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
	core.MarkShown(core.Target{}, owner) // the agent's own ci-scope wait printed it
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
	approved.Reason, approved.RequestID = "owner-approved", 42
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

func TestWaiterKeepsWaitingForTargetRefreshedDuringThePoll(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	refreshed := false
	f := newFakeHook(func(now time.Time, calls int) (core.Verdict, error) {
		if !refreshed && now.Sub(start) >= notTrackedGrace { // gh pr create records the head while this poll runs
			refreshed = true
			again := repoTarget("/repos/CI Scope Swift", now.Add(time.Millisecond))
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, again) }); err != nil {
				t.Error(err)
			}
		}
		return core.Verdict{State: "NOT-TRACKED"}, nil
	})
	code, _ := waiterRun(t, f)
	if elapsed := f.now().Sub(start); code != 0 || len(readSession(sid)) != 0 || elapsed < 2*notTrackedGrace || elapsed > 2*notTrackedGrace+5*time.Second {
		t.Fatalf("code=%d elapsed=%s session=%+v", code, elapsed, readSession(sid))
	}
}

func TestPushedFailedCommandWithoutPushDropsTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), false)
	in, ok := parseHookInput([]byte(`{"hook_event_name":"PostToolUseFailure","session_id":"` + sid + `","cwd":` + core.MustJSON(root) + `,"tool_name":"Bash","tool_input":{"command":"git push"},"error":"Exit code 128"}`))
	if !ok {
		t.Fatal("input")
	}
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	env := f.env()
	env.pushed = liveHookEnv(t.Context()).pushed // real git: the commit is not on the remote
	if code := runHookPushed("claude", false, in, env, &bytes.Buffer{}); code != 0 || len(readSession(sid)) != 0 {
		t.Fatalf("code=%d session=%+v", code, readSession(sid))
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
