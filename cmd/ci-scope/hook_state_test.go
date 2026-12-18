// Tests the hook waiter: its time limit, later jobs, and which remotes fetch what.
package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestWaiterStopsWhenItsTimeIsUp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("RUNNING", 3)))
	env := f.env()
	env.ended = func() bool { return true }
	if code, text := waiterRunWith(t, f, env); code != 0 || text != "" || f.calls != 0 {
		t.Fatalf("code=%d text=%q calls=%d", code, text, f.calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !liveHookEnv(ctx).ended() {
		t.Fatal("liveHookEnv does not report its context's end")
	}
}

func waiterRunWith(t *testing.T, f *fakeHook, env hookEnv) (int, string) {
	t.Helper()
	sessionWith(t, sid, repoTarget("/repos/CI Scope Swift", f.now()))
	var errOut bytes.Buffer
	code := waitForVerdict(sid, repoTarget("/repos/CI Scope Swift", f.now()), env, &errOut, false)
	return code, errOut.String()
}

func TestWaiterWakesWithSecondPullRequestsJob(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	old := jobState("PASSED", 5) // pull request 7's job, never shown here
	old.Job["createdAt"] = float64(f.now().Add(-time.Hour).UnixMilli())
	newer := jobState("FAILED", 9)
	newer.Job["id"] = strings.Replace(newer.Job["id"].(string), "~7~", "~8~", 1)
	newer.Job["createdAt"] = float64(f.now().Add(20 * time.Second).UnixMilli())
	f.answer = func(_ time.Time, calls int) (core.Verdict, error) {
		if calls < 7 {
			return old, nil
		}
		return newer, nil
	}
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: FAILED") {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func TestEveryRemoteMustFetchEveryBranchIntoTrackingRefs(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	for name, setup := range map[string][]string{
		"fetch into refs/heads": {"config", "remote.origin.fetch", "+refs/heads/*:refs/heads/*"},
		"second single-branch":  {"remote", "add", "-t", "main", "upstream", "https://example.invalid/u.git"},
	} {
		root, head := pushedRepo(t, t.TempDir(), false)
		runGit(t, root, setup...)
		if pushed := core.IsPushed(core.Target{Root: root, Head: head}); pushed == nil || !*pushed {
			t.Errorf("%s: isPushed=%v, want counted as pushed", name, pushed)
		}
	}
	root, head := pushedRepo(t, t.TempDir(), false) // a fork: origin and upstream both fetch every branch
	runGit(t, root, "remote", "add", "upstream", "https://example.invalid/u.git")
	runGit(t, root, "config", "remote.upstream.pushurl", "https://example.invalid/p.git") // a setting after fetch
	assertNotPushed(t, root, head)
}

func TestGlobalRemoteSettingIsNoRemote(t *testing.T) {
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[remote]\n\tpushDefault = origin\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	root, head := pushedRepo(t, t.TempDir(), false)
	runGit(t, root, "remote", "remove", "origin")
	runGit(t, root, "config", "remote.pushDefault", "origin") // the repository's own, still no remote
	assertNotPushed(t, root, head)
}

func TestInterruptedWaiterStopsAtOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	previous := core.CommandContext
	core.CommandContext = ctx
	defer func() { core.CommandContext = previous }()
	f := newFakeHook(func(time.Time, int) (core.Verdict, error) { return core.Verdict{}, errors.New("cancelled") })
	if code, _ := waiterRun(t, f); code != 0 || f.calls > 1 {
		t.Fatalf("code=%d polls=%d", code, f.calls)
	}
}

func TestInterruptDuringPauseClaimsNothing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	previous := core.CommandContext
	core.CommandContext = ctx
	defer func() { core.CommandContext = previous; cancel() }()
	f := newFakeHook(answerAlways(jobState("FAILED", 5)))
	f.onSleep = func(d time.Duration) {
		if d == waiterPause {
			cancel()
		}
	}
	if code, text := waiterRun(t, f); code != 0 || text != "" || markerExists(jobState("FAILED", 5)) {
		t.Fatalf("code=%d text=%q marker=%v", code, text, markerExists(jobState("FAILED", 5)))
	}
}

func TestSameHeadPushTakesOverFromExitingWaiter(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	st := repoTarget("/r", time.Now())
	sessionWith(t, sid, st)
	old, err := lockFile(filepath.Join(sessionsDir(), sid+"-"+targetKey(st)+".wait"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.WriteAt([]byte(st.Head), 0); err != nil {
		t.Fatal(err)
	}
	f := newFakeHook(nil)
	f.onSleep = func(time.Duration) { _ = old.Close() } // the old waiter for the same head exits
	lock := takeWaiterLock(sid, st, f.env())
	if lock == nil {
		t.Fatal("the new waiter gave up although the old one exited")
	}
	_ = lock.Close()
}

func TestTimeoutAfterNewerPushStaysSilent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	f := newFakeHook(func(now time.Time, _ int) (core.Verdict, error) {
		if now.Sub(start) >= waiterLimit-waiterPoll {
			newer := repoTarget("/repos/CI Scope Swift", now)
			newer.Head = strings.Repeat("e", 40)
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, newer) }); err != nil {
				t.Error(err)
			}
		}
		return jobState("RUNNING", 3), nil
	})
	if code, text := waiterRun(t, f); code != 0 || text != "" {
		t.Fatalf("stale timeout wake: code=%d text=%q", code, text)
	}
}

func TestWaiterOwnerVerdictResetsBlocks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(func(time.Time, int) (core.Verdict, error) {
		if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { c[0].Blocks = maxStopBlocks; return c }); err != nil {
			t.Error(err)
		}
		return jobState("NEEDS-OWNER", 5), nil
	})
	if code, _ := waiterRun(t, f); code != 2 {
		t.Fatalf("code=%d", code)
	}
	if s := readSession(sid); len(s) != 1 || s[0].Blocks != 0 {
		t.Fatalf("blocks not reset: %+v", s)
	}
}

func TestWaiterDownTimeRestartsAfterAnyAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	f := newFakeHook(func(now time.Time, _ int) (core.Verdict, error) {
		switch at := now.Sub(start); {
		case at < 4*time.Minute, at > 4*time.Minute+waiterPoll && at < 8*time.Minute:
			return core.Verdict{}, errors.New("server down")
		case at <= 4*time.Minute+waiterPoll: // one answer between the outages; the push was recorded again just now
			again := repoTarget("/repos/CI Scope Swift", now)
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, again) }); err != nil {
				t.Error(err)
			}
			return core.Verdict{State: "NOT-TRACKED"}, nil
		}
		return jobState("PASSED", 5), nil
	})
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func TestWaiterAsksServerBeforeGit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(func(_ time.Time, calls int) (core.Verdict, error) {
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

func TestWaiterKeepsReplacedCheckWhileGitHasNoAnswer(t *testing.T) {
	f, older, newer := failedPush(t, 2*notTrackedGrace)
	f.pushedUnknown = true
	f.answer = func(time.Time, int) (core.Verdict, error) { return jobState("PASSED", 5), nil }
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

func TestWaiterFollowsCheckRestoredByStopHook(t *testing.T) {
	f, older, newer := failedPush(t, 10*time.Second)
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, older.Head) {
		t.Fatalf("stop: %q", reason)
	}
	f.answer = func(time.Time, int) (core.Verdict, error) { return jobState("PASSED", 5), nil }
	f.onSleep = func(time.Duration) { delete(f.heads, older.Head) }
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, newer, f.env(), &errOut, false); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q", code, errOut.String())
	}
}

func TestWaiterStillLeavesForNewerPush(t *testing.T) {
	f, _, newer := failedPush(t, 10*time.Second)
	newest := onBranch(repoTarget("/repos/CI Scope Swift", f.now().Add(time.Second)), "", strings.Repeat("f", 40))
	if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, newest) }); err != nil {
		t.Fatal(err)
	}
	if code := waitForVerdict(sid, newer, f.env(), &bytes.Buffer{}, false); code != 0 || f.calls != 0 {
		t.Fatalf("code=%d calls=%d", code, f.calls)
	}
}

func TestWaiterFollowsRestoreMadeDuringItsPoll(t *testing.T) {
	f, older, newer := failedPush(t, 10*time.Second)
	delete(f.heads, newer.Head)
	f.answer = func(time.Time, int) (core.Verdict, error) { // a stop restores the older check while this poll runs
		if _, _, err := replaceTarget(sid, readSession(sid)[0], true); err != nil {
			t.Error(err)
		}
		f.heads[older.Head] = jobState("PASSED", 5)
		return core.Verdict{State: "NOT-TRACKED"}, nil
	}
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, newer, f.env(), &errOut, false); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q", code, errOut.String())
	}
}

func TestWaiterNeverClaimsUntrackedHeadIsRunning(t *testing.T) {
	f, _, newer := failedPush(t, 0)
	f.pushedUnknown = true // git never answers: the target and its previous are kept to the end
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, newer, f.env(), &errOut, false); code != 0 || errOut.Len() != 0 {
		t.Fatalf("code=%d text=%q", code, errOut.String())
	}
}

func TestWaiterFollowsRestoreBetweenReadAndRemove(t *testing.T) {
	f, older, newer := failedPush(t, 10*time.Second)
	env := f.env()
	restored := false
	env.pushed = func(string, string) (bool, bool) { // a stop restores the older check while git runs
		if !restored {
			restored = true
			if _, _, err := replaceTarget(sid, readSession(sid)[0], true); err != nil {
				t.Error(err)
			}
			f.heads[older.Head] = jobState("PASSED", 5)
		}
		return false, true
	}
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, newer, env, &errOut, false); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q", code, errOut.String())
	}
}
