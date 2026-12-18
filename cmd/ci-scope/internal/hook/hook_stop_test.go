// Tests the Stop hook: one block per unfinished state, one showing per verdict, the 12-block bound.
package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

const sid = "session-1"

func stopOnce(t *testing.T, f *fakeHook) (string, map[string]any) {
	t.Helper()
	var out bytes.Buffer
	if code := runHookStop(hookInput{sessionID: sid}, f.env(), &out); code != 0 {
		t.Fatalf("stop exit %d", code)
	}
	if out.Len() == 0 {
		return "", nil
	}
	var reply map[string]any
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
		t.Fatalf("stop output is not JSON: %q", out.String())
	}
	return core.StringValue(reply["reason"]), reply
}

func TestStopBlocksForEachUnfinishedState(t *testing.T) {
	for _, state := range []string{"QUEUED", "RUNNING", "AGENT-OFFLINE"} {
		t.Run(state, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			f := newFakeHook(answerAlways(jobState(state, 5)))
			sessionWith(t, sid, repoTarget("/repos/CI Scope Swift", f.now()))
			reason, reply := stopOnce(t, f)
			if reply["decision"] != "block" || !strings.Contains(reason, "is still running") || !strings.Contains(reason, "Do not ask the user") {
				t.Fatalf("reply %v", reply)
			}
			assertWaitCommand(t, reason)
			if readSession(sid)[0].Blocks != 1 {
				t.Fatalf("block not counted: %+v", readSession(sid))
			}
		})
	}
}

func assertWaitCommand(t *testing.T, text string) {
	t.Helper()
	want := "ci-scope wait --root '/repos/CI Scope Swift' --repository owner/repo --head " + testHead + " (Bash timeout 600000 ms)"
	if !strings.Contains(text, want) {
		t.Fatalf("message lacks %q: %q", want, text)
	}
}

func TestStopShowsEachFinalVerdictOnceAndDropsTarget(t *testing.T) {
	for _, state := range []string{"PASSED", "FAILED", "CANCELLED", "ENVIRONMENT-ERROR"} {
		t.Run(state, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			f := newFakeHook(answerAlways(jobState(state, 5)))
			sessionWith(t, sid, repoTarget("/r", f.now()))
			reason, _ := stopOnce(t, f)
			if !strings.HasPrefix(reason, "CI Scope: "+state+" — ") || !strings.Contains(reason, "next: ") {
				t.Fatalf("verdict not shown: %q", reason)
			}
			if len(readSession(sid)) != 0 || !markerExists(jobState(state, 5)) {
				t.Fatal("final target kept, or no marker")
			}
			sessionWith(t, sid, repoTarget("/r", f.now()))
			if again, _ := stopOnce(t, f); again != "" {
				t.Fatalf("verdict shown twice: %q", again)
			}
		})
	}
}

func TestStopStaysSilentWhenMarkerExists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	v := jobState("FAILED", 9)
	core.MarkShown(core.Target{}, v) // what ci-scope status / wait writes after printing
	f := newFakeHook(answerAlways(v))
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, reply := stopOnce(t, f); reply != nil {
		t.Fatalf("shown although the agent read it: %q", reason)
	}
	if len(readSession(sid)) != 0 {
		t.Fatal("target kept")
	}
}

func TestClaimRaceHasOneWinner(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	v := jobState("PASSED", 11)
	wins := 0
	var mu sync.Mutex
	var group sync.WaitGroup
	for range 16 {
		group.Add(1)
		go func() {
			defer group.Done()
			if claimVerdict(v) == claimed {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	group.Wait()
	if wins != 1 {
		t.Fatalf("%d winners", wins)
	}
}

func TestStopBlockBoundAndLaterVerdict(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	running := true
	f := newFakeHook(func(time.Time, int) (core.Verdict, error) {
		if running {
			return jobState("RUNNING", 5), nil
		}
		return jobState("PASSED", 6), nil
	})
	sessionWith(t, sid, repoTarget("/r", f.now()))
	for i := 1; i <= maxStopBlocks; i++ {
		if _, reply := stopOnce(t, f); reply["decision"] != "block" {
			t.Fatalf("stop %d did not block: %v", i, reply)
		}
	}
	_, reply := stopOnce(t, f)
	if reply["decision"] != nil || !strings.Contains(core.StringValue(reply["systemMessage"]), "still unfinished") {
		t.Fatalf("13th stop: %v", reply)
	}
	if len(readSession(sid)) != 1 {
		t.Fatal("target dropped after the bound")
	}
	running = false
	if reason, _ := stopOnce(t, f); !strings.HasPrefix(reason, "CI Scope: PASSED") {
		t.Fatalf("final verdict after the bound not shown: %q", reason)
	}
}

func TestStopNeedsOwnerThenRerunThenRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	answers := []core.Verdict{jobState("NEEDS-OWNER", 5), jobState("NEEDS-OWNER", 5), jobState("RUNNING", 8), jobState("FAILED", 9)}
	f := newFakeHook(func(_ time.Time, calls int) (core.Verdict, error) { return answers[min(calls, len(answers))-1], nil })
	sessionWith(t, sid, repoTarget("/r", f.now()))
	reason, _ := stopOnce(t, f)
	if !strings.HasPrefix(reason, "CI Scope: NEEDS-OWNER") || !strings.Contains(reason, "request #42") {
		t.Fatalf("owner request not shown: %q", reason)
	}
	if again, _ := stopOnce(t, f); again != "" {
		t.Fatalf("same NEEDS-OWNER shown again: %q", again)
	}
	if rerun, _ := stopOnce(t, f); !strings.Contains(rerun, "is still running") {
		t.Fatalf("post-approval rerun did not block: %q", rerun)
	}
	if final, _ := stopOnce(t, f); !strings.HasPrefix(final, "CI Scope: FAILED") {
		t.Fatalf("final after owner decision: %q", final)
	}
}

func TestStopOwnerRejectShowsFailedForSameJob(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	answers := []core.Verdict{jobState("NEEDS-OWNER", 5), jobState("FAILED", 5)}
	f := newFakeHook(func(_ time.Time, calls int) (core.Verdict, error) { return answers[min(calls, 2)-1], nil })
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if first, _ := stopOnce(t, f); !strings.HasPrefix(first, "CI Scope: NEEDS-OWNER") {
		t.Fatalf("first: %q", first)
	}
	if second, _ := stopOnce(t, f); !strings.HasPrefix(second, "CI Scope: FAILED") {
		t.Fatalf("reject with unchanged updatedAt not shown: %q", second)
	}
}

func TestStopNotTracked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		age    time.Duration
		pushed bool
		block  bool
	}{{"10s pushed", 10 * time.Second, true, true}, {"10s not pushed", 10 * time.Second, false, false}, {"91s pushed", 91 * time.Second, true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
			f.isPushed = tc.pushed
			sessionWith(t, sid, repoTarget("/repos/CI Scope Swift", f.now()))
			f.advance(tc.age)
			reason, _ := stopOnce(t, f)
			if (reason != "") != tc.block || len(readSession(sid)) != map[bool]int{true: 1, false: 0}[tc.block] {
				t.Fatalf("reason %q session %+v", reason, readSession(sid))
			}
			if tc.block {
				assertWaitCommand(t, reason)
			}
		})
	}
}

func TestStopServerErrorKeepsTargetWithoutBlocking(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(func(time.Time, int) (core.Verdict, error) { return core.Verdict{}, errors.New("down") })
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, reply := stopOnce(t, f); reply != nil {
		t.Fatalf("blocked on a server error: %q", reason)
	}
	if len(readSession(sid)) != 1 {
		t.Fatal("target lost on a server error")
	}
}

func TestStopSeveralTargetsInOneMessage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("RUNNING", 5)))
	other := repoTarget("/r2", f.now())
	other.Repository = "owner/other"
	sessionWith(t, sid, repoTarget("/r", f.now()), other)
	reason, _ := stopOnce(t, f)
	if !strings.Contains(reason, "--repository owner/repo") || !strings.Contains(reason, "--repository owner/other") {
		t.Fatalf("one target missing: %q", reason)
	}
	for _, st := range readSession(sid) {
		if st.Blocks != 1 {
			t.Fatalf("blocks %+v", readSession(sid))
		}
	}
}

func TestStopAnswerAfterBudgetDoesNotBlock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var f *fakeHook
	f = newFakeHook(func(time.Time, int) (core.Verdict, error) {
		f.advance(stopBudget + time.Second) // a server that answers after the budget
		return jobState("RUNNING", 5), nil
	})
	sessionWith(t, sid, repoTarget("/r", f.now()))
	if reason, reply := stopOnce(t, f); reply != nil {
		t.Fatalf("blocked on a late answer: %q", reason)
	}
}

func TestStopPastDeadlineAfterGitDoesNotBlock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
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
	judging.state = func(core.Target, time.Duration) (core.Verdict, error) { panic("judging") }
	starting := f.env()
	starting.now = func() time.Time { panic("starting") }
	for _, env := range []hookEnv{judging, starting} {
		var out bytes.Buffer
		if code := runHookStop(hookInput{sessionID: sid}, env, &out); code != 0 || out.Len() != 0 {
			t.Fatalf("code=%d out=%q", code, out.String())
		}
	}
}

func TestWaiterShowsEarlierVerdictAfterWindow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	old := jobState("PASSED", 5)
	old.Job["createdAt"] = float64(f.now().Add(-time.Hour).UnixMilli())
	f.answer = answerAlways(old)
	started := f.now()
	if code, text := waiterRun(t, f); code != 2 || !strings.HasPrefix(text, "CI Scope: PASSED") || f.now().Sub(started) < notTrackedGrace {
		t.Fatalf("code=%d text=%q after %s", code, text, f.now().Sub(started))
	}
}
