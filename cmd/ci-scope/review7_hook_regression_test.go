// Regressions from hook review round 7: a check put back by the Stop hook keeps its waiter and its one showing.
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestWaiterFollowsCheckRestoredByStopHook(t *testing.T) {
	f, older, newer := failedPush(t, 10*time.Second)
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, older.Head) {
		t.Fatalf("stop: %q", reason)
	}
	f.answer = func(time.Time, int) (verdict, error) { return jobState("PASSED", 5), nil }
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

func TestRestoreDoesNotReshowOwnerRequestWithoutMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(nil)
	older := repoTarget("/r", f.now().Add(-time.Hour))
	newer := onBranch(repoTarget("/r", f.now()), "", strings.Repeat("e", 40))
	f.heads = map[string]verdict{older.Head: jobState("NEEDS-OWNER", 5), newer.Head: {state: "NOT-TRACKED"}}
	f.unpushed = map[string]bool{newer.Head: true}
	sessionWith(t, sid, older)
	if first, _ := stopOnce(t, f); first == "" {
		t.Fatal("owner request hidden")
	}
	if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, newer) }); err != nil {
		t.Fatal(err)
	}
	if again, _ := stopOnce(t, f); again != "" {
		t.Fatalf("owner request shown again after a failed push: %q", again)
	}
	if got := readSession(sid); len(got) != 1 || got[0].Head != older.Head {
		t.Fatalf("older check not restored: %+v", got)
	}
}

func TestOwnerRequestShownWithoutMarkerNotShownAgainOnceWritable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(answerAlways(jobState("NEEDS-OWNER", 5)))
	sessionWith(t, sid, repoTarget("/repos/CI Scope Swift", f.now()))
	if first, _ := stopOnce(t, f); first == "" {
		t.Fatal("owner request hidden")
	}
	if err := os.Remove(shownDir()); err != nil { // the marker folder can be written again
		t.Fatal(err)
	}
	if again, _ := stopOnce(t, f); again != "" {
		t.Fatalf("stop showed it again: %q", again)
	}
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, readSession(sid)[0], f.env(), &errOut, false); code != 0 || errOut.Len() != 0 {
		t.Fatalf("waiter showed it again: code=%d %q", code, errOut.String())
	}
}

func TestWrapperChdirOptions(t *testing.T) {
	for command, want := range map[string][]string{
		"env --chdir=/repo git push":       {"/repo"},
		"env --chdir /repo git push":       {"/repo"},
		"env -C /repo git push":            {"/repo"},
		"sudo -D /repo git push":           {"/repo"},
		"sudo --chdir=/repo git push":      {"/repo"},
		"env --unset X git push":           {"/work"},
		"env --chdir=/repo true; git push": {"/work"},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestIsPushedWithoutOriginOrWithoutRemote(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	root, head := pushedRepo(t, t.TempDir(), false)
	runGit(t, root, "remote", "rename", "origin", "upstream") // a fork's remote: still every branch fetched
	assertNotPushed(t, root, head)
	runGit(t, root, "remote", "remove", "upstream")
	assertNotPushed(t, root, head)
}

func assertNotPushed(t *testing.T, root, head string) {
	t.Helper()
	if pushed := isPushed(target{root: root, head: head}); pushed == nil || *pushed {
		t.Fatalf("isPushed=%v, want false", pushed)
	}
	if pushed, known := headOnRemote(t.Context(), root, head); pushed || !known {
		t.Fatalf("headOnRemote=%v,%v", pushed, known)
	}
}

func TestUnclosedArithmeticStaysLinear(t *testing.T) {
	for _, unit := range []string{"((", "$( ((x) ) )\n", `"$(((x)))"`} {
		assertLinear(t, unit)
	}
}

// assertLinear: four times the input takes about four times as long, not sixteen.
func assertLinear(t *testing.T, unit string) {
	t.Helper()
	timed := func(n int) time.Duration {
		command := strings.Repeat(unit, n) + " && git push"
		best := time.Hour
		for range 2 {
			started := time.Now()
			pushDirectories(command, "/work")
			best = min(best, time.Since(started))
		}
		return best
	}
	// Four times the input: about four times the time when linear, sixteen when quadratic.
	n := (1 << 17) / len(unit)
	small, large := timed(n), timed(4*n)
	if large > 9*small {
		t.Fatalf("%q not linear: %s for 4x the input of %s", unit, large, small)
	}
}

func TestHeadOnRemoteInWorktreeOfBareClone(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	origin, _ := pushedRepo(t, t.TempDir(), true)
	bare := filepath.Join(t.TempDir(), "repo.git")
	runGit(t, origin, "clone", "-q", "--bare", ".", bare)
	runGit(t, bare, "remote", "set-url", "origin", origin)
	worktree := filepath.Join(t.TempDir(), "feat")
	runGit(t, bare, "worktree", "add", "-q", "-b", "feat", worktree)
	runGit(t, worktree, "commit", "-q", "--allow-empty", "-m", "two")
	runGit(t, worktree, "push", "-q", "-u", "origin", "feat")
	if pushed, known := headOnRemote(t.Context(), worktree, runGit(t, worktree, "rev-parse", "HEAD")); !pushed || !known {
		t.Fatalf("pushed=%v known=%v", pushed, known)
	}
}

func TestWaiterFollowsRestoreMadeDuringItsPoll(t *testing.T) {
	f, older, newer := failedPush(t, 10*time.Second)
	delete(f.heads, newer.Head)
	f.answer = func(time.Time, int) (verdict, error) { // a stop restores the older check while this poll runs
		if _, _, err := replaceTarget(sid, readSession(sid)[0], true); err != nil {
			t.Error(err)
		}
		f.heads[older.Head] = jobState("PASSED", 5)
		return verdict{state: "NOT-TRACKED"}, nil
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
