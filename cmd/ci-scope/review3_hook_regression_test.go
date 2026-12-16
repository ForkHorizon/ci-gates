// Regressions from hook review round 3: one-time showing without markers, interrupts, locks and backgrounds.
package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUnwritableMarkerStopSilentWhenWaiterRemovedTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(func(time.Time, int) (verdict, error) {
		if _, err := dropTarget(sid, repoTarget("/r", time.Unix(1_800_000_000, 0))); err != nil { // the waiter shows it
			t.Error(err)
		}
		return jobState("PASSED", 5), nil
	})
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, reply := stopOnce(t, f); reply != nil {
		t.Fatalf("shown by both: %q", reason)
	}
}

func TestUnwritableMarkerRefreshDuringStopShowsOnceLater(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	refreshed := false
	f := newFakeHook(func(now time.Time, _ int) (verdict, error) {
		if !refreshed { // gh pr ready records the head again while this stop runs
			refreshed = true
			again := repoTarget("/r", now.Add(time.Second))
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, again) }); err != nil {
				t.Error(err)
			}
		}
		return jobState("PASSED", 5), nil
	})
	sessionWith(t, sid, repoTarget("/r", f.now()))
	first, _ := stopOnce(t, f)
	second, _ := stopOnce(t, f)
	third, _ := stopOnce(t, f)
	if first != "" || !strings.HasPrefix(second, "CI Scope: PASSED") || third != "" {
		t.Fatalf("first=%q second=%q third=%q", first, second, third)
	}
}

func TestInterruptDuringPauseClaimsNothing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	previous := commandContext
	commandContext = ctx
	defer func() { commandContext = previous; cancel() }()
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
	f := newFakeHook(func(now time.Time, _ int) (verdict, error) {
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

func TestBackgroundPushIsNotDroppedBeforeItLands(t *testing.T) {
	for _, input := range []hookInput{pushedInput("git push &", ""), {sessionID: sid, toolName: "Bash", command: "git push", background: true}} {
		t.Setenv("HOME", t.TempDir())
		root, _ := pushedRepo(t, t.TempDir(), false)
		input.cwd = root
		f := newFakeHook(answerAlways(verdict{state: "NOT-TRACKED"}))
		f.isPushed = false // the push is still running when the hook starts
		start := f.now()
		if code := runHookPushed("claude", false, input, f.env(), &bytes.Buffer{}); code != 0 || f.now().Sub(start) < notTrackedGrace {
			t.Fatalf("%+v: code=%d waited %s", input, code, f.now().Sub(start))
		}
	}
	if in, _ := parseHookInput([]byte(`{"tool_input":{"command":"git push","run_in_background":true}}`)); !in.background {
		t.Fatal("run_in_background not read")
	}
}

func TestLongCdChainStaysFast(t *testing.T) {
	got, _ := pushDirectories(strings.Repeat("cd a/b/c && ", 1<<10)+"git push", "/work")
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("got %q", got)
	}
	assertLinear(t, "cd a/b/c && true") // a time ratio, not a fixed bound: holds on a loaded machine under -race
}

func TestUnwritableMarkerOwnerRequestNotRepeatedAfterSameHeadPush(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(answerAlways(jobState("NEEDS-OWNER", 5)))
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if first, _ := stopOnce(t, f); first == "" {
		t.Fatal("owner request hidden")
	}
	again := repoTarget("/r", f.now().Add(time.Minute)) // gh pr ready records the same head
	if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, again) }); err != nil {
		t.Fatal(err)
	}
	if second, _ := stopOnce(t, f); second != "" {
		t.Fatalf("shown again after a same-head push: %q", second)
	}
}
