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
	old.job["createdAt"] = float64(f.now().Add(-time.Hour).UnixMilli())
	newer := jobState("FAILED", 9)
	newer.job["id"] = strings.Replace(newer.job["id"].(string), "~7~", "~8~", 1)
	newer.job["createdAt"] = float64(f.now().Add(20 * time.Second).UnixMilli())
	f.answer = func(_ time.Time, calls int) (verdict, error) {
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
		if pushed := isPushed(target{root: root, head: head}); pushed == nil || !*pushed {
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
	previous := commandContext
	commandContext = ctx
	defer func() { commandContext = previous }()
	f := newFakeHook(func(time.Time, int) (verdict, error) { return verdict{}, errors.New("cancelled") })
	if code, _ := waiterRun(t, f); code != 0 || f.calls > 1 {
		t.Fatalf("code=%d polls=%d", code, f.calls)
	}
}
