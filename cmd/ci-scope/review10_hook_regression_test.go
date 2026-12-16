// Regressions from hook review round 10: a restore by the waiter during a stop, matching pushes, one message.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStopCountsBlockWhenWaiterRestoresMeanwhile(t *testing.T) {
	f, older, _ := failedPush(t, 10*time.Second)
	env := f.env()
	judge := env.state
	env.state = func(tg target, budget time.Duration) (verdict, error) {
		if tg.head == older.Head { // the waiter puts the older check back while this stop judges it
			if _, _, err := replaceTarget(sid, readSession(sid)[0], true); err != nil {
				t.Error(err)
			}
		}
		return judge(tg, budget)
	}
	var out bytes.Buffer
	if code := runHookStop(hookInput{sessionID: sid}, env, &out); code != 0 || !strings.Contains(out.String(), older.Head) {
		t.Fatalf("code=%d out=%q", code, out.String())
	}
	if got := readSession(sid); len(got) != 1 || got[0].Head != older.Head || got[0].Blocks != 1 {
		t.Fatalf("block not counted on the restored check: %+v", got)
	}
}

func TestMatchingPushRefspec(t *testing.T) {
	for command, want := range map[string][]string{
		"git push origin :":    {"/work"},
		"git push origin :old": {},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestTwoBranchesAtOneHeadBlockWithOneMessage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("RUNNING", 3)))
	a := onBranch(repoTarget("/r", f.now()), "feat", testHead)
	b := onBranch(repoTarget("/r", f.now()), "copy", testHead)
	sessionWith(t, sid, a, b)
	var out bytes.Buffer
	if code := runHookStop(hookInput{sessionID: sid}, f.env(), &out); code != 0 {
		t.Fatal(code)
	}
	var reply map[string]any
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reason := stringValue(reply["reason"]); strings.Count(reason, "still running") != 1 {
		t.Fatalf("reason=%q", reason)
	}
}

func TestStopResultNotAppliedToNewerPushMadeMeanwhile(t *testing.T) {
	f, older, _ := failedPush(t, 10*time.Second)
	env := f.env()
	judge := env.state
	newest := onBranch(repoTarget("/repos/CI Scope Swift", f.now().Add(time.Second)), "", strings.Repeat("d", 40))
	env.state = func(tg target, budget time.Duration) (verdict, error) {
		if tg.head == older.Head { // a newer push replaces the failed one while this stop judges
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, newest) }); err != nil {
				t.Error(err)
			}
		}
		return judge(tg, budget)
	}
	var out bytes.Buffer
	if code := runHookStop(hookInput{sessionID: sid}, env, &out); code != 0 || out.Len() != 0 {
		t.Fatalf("code=%d out=%q", code, out.String())
	}
	if got := readSession(sid); len(got) != 1 || got[0].Head != newest.Head || got[0].Blocks != 0 {
		t.Fatalf("result applied to the newer push: %+v", got)
	}
}

func TestAssignmentWithUnknownValueStillPrefixesPush(t *testing.T) {
	for command, want := range map[string][]string{
		`GIT_SSH_COMMAND="ssh -i $HOME/.ssh/k" git push`: {"/work"},
		"GH_TOKEN=$(cat tok) gh pr create --fill":        {"/work"},
		"env GH_TOKEN=$T gh pr create --fill":            {"/work"},
		"$GIT push":                                      {},
		`git -C "$R" push`:                               {""},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestStopPastDeadlineAfterGitDoesNotBlock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(verdict{state: "NOT-TRACKED"}))
	sessionWith(t, sid, repoTarget("/r", f.now()))
	env := f.env()
	env.pushed = func(string, string) (bool, bool) { f.advance(stopBudget + time.Millisecond); return true, true } // git answers late
	var out bytes.Buffer
	if code := runHookStop(hookInput{sessionID: sid}, env, &out); code != 0 || out.Len() != 0 || len(readSession(sid)) != 1 {
		t.Fatalf("code=%d out=%q session=%+v", code, out.String(), readSession(sid))
	}
}

func TestStopCrashLetsTurnEnd(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	sessionWith(t, sid, repoTarget("/r", f.now()))
	judging := f.env()
	judging.state = func(target, time.Duration) (verdict, error) { panic("judging") }
	starting := f.env()
	starting.now = func() time.Time { panic("starting") }
	for _, env := range []hookEnv{judging, starting} {
		var out bytes.Buffer
		if code := runHookStop(hookInput{sessionID: sid}, env, &out); code != 0 || out.Len() != 0 {
			t.Fatalf("code=%d out=%q", code, out.String())
		}
	}
}

func TestPullRequestCommandsNamingAnotherPullRequest(t *testing.T) {
	for command, want := range map[string][]string{
		"gh pr ready --undo":                               {},
		"gh pr ready https://github.com/o/r/pull/5":        {},
		"gh pr create --head other --fill":                 {},
		"gh pr create -H other --fill":                     {},
		"gh pr create --head=other":                        {},
		`gh pr create --title "Fix it" --body "x" --draft`: {"/work"},
		"git push -onodeploy origin feat":                  {"/work"},
		"git push -fonodeploy origin feat":                 {"/work"},
		"git push -o nodeploy origin feat":                 {"/work"},
		"git push -no x origin":                            {},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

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

func TestHooksWithoutHomeWriteNothing(t *testing.T) {
	t.Setenv("HOME", "")
	dir := t.TempDir()
	t.Chdir(dir)
	root, _ := pushedRepo(t, filepath.Join(dir, "repo"), true)
	for _, args := range [][]string{{"pushed", "--agent", "codex"}, {"stop"}} {
		input := `{"session_id":"` + sid + `","cwd":` + mustJSON(root) + `,"tool_name":"Bash","tool_input":{"command":"git push"}}`
		if code, out, _, _ := hookRun(args, input); code != 0 || out != "" {
			t.Fatalf("%v: code=%d out=%q", args, code, out)
		}
	}
	for _, place := range []string{dir, root} {
		if _, err := os.Stat(filepath.Join(place, ".cache")); !os.IsNotExist(err) {
			t.Fatalf("state written under %s", place)
		}
	}
}
