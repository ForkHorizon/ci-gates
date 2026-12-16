// Regressions from hook review round 9: failed pushes in a row keep the check that did reach the remote.
package main

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// failedTwice: A's check runs; B and C were recorded by two failed pushes in a row.
func failedTwice(t *testing.T) (*fakeHook, sessionTarget, sessionTarget) {
	t.Helper()
	f, older, _ := failedPush(t, 20*time.Second)
	c := onBranch(repoTarget("/repos/CI Scope Swift", f.now().Add(-10*time.Second)), "", strings.Repeat("c", 40))
	f.heads[c.Head], f.unpushed[c.Head] = verdict{state: "NOT-TRACKED"}, true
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
	f.answer = func(time.Time, int) (verdict, error) { return jobState("PASSED", 5), nil }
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

func TestReplacedTargetsChainIsBounded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := repoTarget("/r", time.Unix(1_800_000_000, 0))
	for i := range 12 {
		next := onBranch(base, "", strings.Repeat(string("0123456789ab"[i]), 40))
		next.PushedAt += int64(i)
		if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, next) }); err != nil {
			t.Fatal(err)
		}
	}
	depth := 0
	for p := readSession(sid)[0].Previous; p != nil; p = p.Previous {
		depth++
	}
	if depth != maxPrevious {
		t.Fatalf("depth %d, want %d", depth, maxPrevious)
	}
}

func TestManyPushesInOneCommandAreBounded(t *testing.T) {
	dirs := []string{"/a", "/b", "/a"}
	for i := range 40 {
		dirs = append(dirs, "/x"+strings.Repeat("y", i))
	}
	got := lastDistinct(append(dirs, "/a"), maxPushDirectories)
	if len(got) != maxPushDirectories || got[len(got)-1] != "/a" || slices.Contains(got, "/b") {
		t.Fatalf("got %q", got)
	}
	if got := lastDistinct([]string{"/a", "/b", "/a"}, maxPushDirectories); !reflect.DeepEqual(got, []string{"/b", "/a"}) {
		t.Fatalf("order: %q", got)
	}
}

func TestAnsiQuotesAndCasePatterns(t *testing.T) {
	for command, want := range map[string][]string{
		`echo $'don\'t' && git push`:                           {"/work"},
		`echo $'a\\' && git push`:                              {"/work"},
		"(cd /r2; case x in a) git push;; esac)":               {"/r2"},
		"case $x in\n(a|b) cd /r3 && git push ;;\n*) ;;\nesac": {"/r3"},
		"case x in a) true;; b) git -C /r4 push;& esac":        {"/r4"},
		"x=$(case y in a) echo;; esac); git push":              {"/work"},
		"(cd /r5); git push":                                   {"/work"},
		"(cd /r6; case x in a) true;; b) git push;; esac)":     {"/r6"},
		"(cd /r9; case x in (a) git push;; esac)":              {"/r9"},
		"(cd /r10; case x in a) true;;& b) git push;; esac)":   {"/r10"},
	} {
		if got, background := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) || background {
			t.Errorf("%q: got %q background=%v, want %q", command, got, background, want)
		}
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

func TestRepeatedPushesInOneCommandRecordOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), true)
	command := strings.Repeat("git -C "+root+" push; ", 300)
	started := time.Now()
	if code := runHookPushed("codex", false, pushedInput(command, "/"), newFakeHook(nil).env(), &bytes.Buffer{}); code != 0 || len(readSession(sid)) != 1 {
		t.Fatalf("code=%d session=%+v", code, readSession(sid))
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Fatalf("took %s", took)
	}
}
