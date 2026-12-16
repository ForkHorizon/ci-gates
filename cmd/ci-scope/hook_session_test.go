// Tests the session file: concurrent writers, corrupt content and the 7-day prune.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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
