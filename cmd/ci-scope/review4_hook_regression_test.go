// Regressions from hook review round 4: background pushes at Stop, owner verdicts from the waiter, lexing.
package main

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStopBlocksForBackgroundPushNotYetOnRemote(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(verdict{state: "NOT-TRACKED"}))
	f.isPushed = false // the push is still running in the background
	st := repoTarget("/r", f.now())
	st.Background = true
	sessionWith(t, sid, st)
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "not registered") {
		t.Fatal("background push dropped as not pushed")
	}
	if len(readSession(sid)) != 1 {
		t.Fatalf("target lost: %+v", readSession(sid))
	}
}

func TestWaiterOwnerVerdictResetsBlocks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(func(time.Time, int) (verdict, error) {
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

func TestWaiterUnwritableMarkerKeepsOwnerApprovedTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	approved := jobState("FAILED", 5)
	approved.reason, approved.requestID = "owner-approved", 42
	f := newFakeHook(answerAlways(approved))
	if code, _ := waiterRun(t, f); code != 0 || len(readSession(sid)) != 1 {
		t.Fatalf("code=%d session=%+v", code, readSession(sid))
	}
}

func TestWaiterDownTimeRestartsAfterAnyAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	f := newFakeHook(func(now time.Time, _ int) (verdict, error) {
		switch at := now.Sub(start); {
		case at < 4*time.Minute, at > 4*time.Minute+waiterPoll && at < 8*time.Minute:
			return verdict{}, errors.New("server down")
		case at <= 4*time.Minute+waiterPoll: // one answer between the outages; the push was recorded again just now
			again := repoTarget("/repos/CI Scope Swift", now)
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, again) }); err != nil {
				t.Error(err)
			}
			return verdict{state: "NOT-TRACKED"}, nil
		}
		return jobState("PASSED", 5), nil
	})
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: PASSED") {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func TestLexerSubshellsAndProcessSubstitution(t *testing.T) {
	for command, want := range map[string][]string{
		"((cd /r && git push) || true)":               {"/r"},
		"diff <(git push) x":                          {"/work"},
		"cat >(git push)":                             {"/work"},
		"(( n = 1 )) && git push":                     {"/work"},
		"((cd /r && git push) ; (cd /s && git push))": {"/r", "/s"},
		"gh pr create -R o/r":                         {},
		"gh pr ready 3 --repo o/r":                    {},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestBackgroundPushIsRecordedAndKeptForSameHead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), true)
	f := newFakeHook(nil)
	for _, command := range []string{"git push &", "gh pr ready 3"} { // the same head again, in the foreground
		if code := runHookPushed("claude", true, pushedInput(command, root), f.env(), &bytes.Buffer{}); code != 0 {
			t.Fatalf("%q: code=%d", command, code)
		}
		if s := readSession(sid); len(s) != 1 || !s[0].Background {
			t.Fatalf("%q: %+v", command, s)
		}
	}
}
