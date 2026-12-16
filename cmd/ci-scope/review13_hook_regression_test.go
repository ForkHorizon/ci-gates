// Regressions from hook review rounds 13-19: jobs from an earlier push, tag pushes, which remotes fetch what.
package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestUnseenJobFromEarlierPushShownAndNewJobFollowed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	old := jobState("PASSED", 5) // pull request 7's job, never shown here
	old.job["createdAt"] = float64(f.now().Add(-time.Hour).UnixMilli())
	newer := jobState("FAILED", 9) // the job of the pull request this push opened
	newer.job["id"] = strings.Replace(newer.job["id"].(string), "~7~", "~8~", 1)
	newer.job["createdAt"] = float64(f.now().Add(20 * time.Second).UnixMilli())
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
	own.job["createdAt"] = float64(f.now().Add(-45 * time.Second).UnixMilli())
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

func TestPushedCrashDoesNotWake(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	env := f.env()
	env.now = func() time.Time { panic("recording") }
	var errOut strings.Builder
	root, _ := pushedRepo(t, t.TempDir(), true)
	if code := runHookPushed("claude", false, pushedInput("git push", root), env, &errOut); code != 0 || errOut.Len() != 0 {
		t.Fatalf("code=%d errOut=%q", code, errOut.String())
	}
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

func TestWaiterShowsEarlierVerdictAfterWindow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	old := jobState("PASSED", 5)
	old.job["createdAt"] = float64(f.now().Add(-time.Hour).UnixMilli())
	f.answer = answerAlways(old)
	started := f.now()
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: PASSED") || f.now().Sub(started) < notTrackedGrace {
		t.Fatalf("code=%d text=%q after %s", code, text, f.now().Sub(started))
	}
}

func TestTagOnlyPushIsNotACommitPush(t *testing.T) {
	for command, want := range map[string][]string{
		"git push origin tag v1":                       {},
		"git push origin refs/tags/v1":                 {},
		"git push origin +refs/tags/v1":                {},
		"git push origin HEAD:refs/tags/v1":            {},
		"git push origin tag v1 feat":                  {"/work"},
		"git push origin refs/tags/v1 HEAD":            {"/work"},
		"git push origin feat":                         {"/work"},
		"git push origin +feat":                        {"/work"},
		"git push origin :old":                         {},
		"git push origin refs/tags/v1:refs/heads/main": {"/work"},
		"git push origin refs/tags/v1:main":            {"/work"}, // a branch main on the remote takes it
		"git push origin +tag v1":                      {"/work"},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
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
