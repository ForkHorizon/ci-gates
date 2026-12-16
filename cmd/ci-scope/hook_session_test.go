// Tests the session file: concurrent writers, corrupt content and the 7-day prune.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
