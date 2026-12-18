// Tests the Stop hook against pushes and waiter restores made while it runs.
package hook

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestStopCountsBlockWhenWaiterRestoresMeanwhile(t *testing.T) {
	f, older, _ := failedPush(t, 10*time.Second)
	env := f.env()
	judge := env.state
	env.state = func(tg core.Target, budget time.Duration) (core.Verdict, error) {
		if tg.Head == older.Head { // the waiter puts the older check back while this stop judges it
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
	if reason := core.StringValue(reply["reason"]); strings.Count(reason, "still running") != 1 {
		t.Fatalf("reason=%q", reason)
	}
}

func TestStopResultNotAppliedToNewerPushMadeMeanwhile(t *testing.T) {
	f, older, _ := failedPush(t, 10*time.Second)
	env := f.env()
	judge := env.state
	newest := onBranch(repoTarget("/repos/CI Scope Swift", f.now().Add(time.Second)), "", strings.Repeat("d", 40))
	env.state = func(tg core.Target, budget time.Duration) (core.Verdict, error) {
		if tg.Head == older.Head { // a newer push replaces the failed one while this stop judges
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
