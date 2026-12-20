//go:build darwin || linux || freebsd

// Tests the waiter on pushes Claude Code runs in the background: it waits while the command runs and judges the
// push from the command's end.
package hook

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestWaiterFollowsClientBackgroundPushUntilVerdict(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, head := pushedRepo(t, t.TempDir(), false)
	output := taskOutput(t, false, time.Time{})
	f := newFakeHook(nil)
	f.isPushed = false
	landAfter := 4 * time.Minute // well past the 90 s window
	start := f.now()
	f.answer = func(now time.Time, _ int) (core.Verdict, error) {
		switch elapsed := now.Sub(start); {
		case elapsed < landAfter:
			return core.Verdict{State: "NOT-TRACKED"}, nil
		case elapsed < landAfter+time.Minute:
			return jobState("RUNNING", start.Add(landAfter).UnixMilli()), nil
		}
		v := jobState("PASSED", start.Add(landAfter+time.Minute).UnixMilli())
		v.Job["headSha"] = head
		return v, nil
	}
	f.onSleep = func(time.Duration) {
		if f.now().Sub(start) >= landAfter && !f.isPushed {
			f.mu.Lock()
			f.isPushed = true
			f.mu.Unlock()
			endTask(t, output, f.now())
		}
	}
	input := hookInput{sessionID: sid, cwd: root, toolName: "Bash", command: "git push", background: true, backgroundOutput: output}
	var errOut bytes.Buffer
	if code := runHookPushed("claude", false, input, f.env(), &errOut); code != 2 || !strings.Contains(errOut.String(), "PASSED") {
		t.Fatalf("code=%d after %s: %q", code, f.now().Sub(start), errOut.String())
	}
}

func TestOwnJobVerdictIsNotHeldWhileTheCommandRuns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), true)
	f := newFakeHook(nil)
	start := f.now()
	v := jobState("FAILED", start.Add(-20*time.Second).UnixMilli())
	v.Job["createdAt"] = float64(start.Add(-30 * time.Second).UnixMilli()) // the push landed before the timeout
	f.answer = answerAlways(v)
	// "git push && make e2e": the push is done, the command still runs in the background.
	input := hookInput{sessionID: sid, cwd: root, toolName: "Bash", command: "git push && make e2e", background: true, backgroundOutput: taskOutput(t, false, time.Time{})}
	var errOut bytes.Buffer
	code := runHookPushed("claude", false, input, f.env(), &errOut)
	if code != 2 || !strings.Contains(errOut.String(), "FAILED") || f.now().Sub(start) > 2*time.Minute {
		t.Fatalf("code=%d after %s: %q", code, f.now().Sub(start), errOut.String())
	}
}

func TestWaiterJudgesEndedBackgroundPushFromItsEnd(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	start := f.now()
	st := repoTarget("/r", start.Add(-4*time.Minute)) // the hook ran at the timeout, long before the push ended
	st.Background, st.BackgroundOutput = true, taskOutput(t, true, start)
	sessionWith(t, sid, st)
	f.answer = func(now time.Time, _ int) (core.Verdict, error) { // the push landed; its job comes 30 s later
		if now.Sub(start) < 30*time.Second {
			return core.Verdict{State: "NOT-TRACKED"}, nil
		}
		return jobState("PASSED", now.UnixMilli()), nil
	}
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, st, f.env(), &errOut, true); code != 2 || !strings.Contains(errOut.String(), "PASSED") {
		t.Fatalf("code=%d: %q", code, errOut.String())
	}
}

func TestWaiterRestoresPreviousOnceFailedBackgroundPushEnds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	start := f.now()
	prev := repoTarget("/r", start.Add(-10*time.Minute))
	prev.Head = strings.Repeat("c", 40)
	st := repoTarget("/r", start.Add(-time.Minute))
	st.Background, st.BackgroundOutput, st.Previous = true, taskOutput(t, true, start), &prev
	sessionWith(t, sid, st)
	f.unpushed = map[string]bool{testHead: true} // the gate rejected the new head
	f.heads = map[string]core.Verdict{prev.Head: jobState("FAILED", start.Add(-5*time.Minute).UnixMilli())}
	var errOut bytes.Buffer
	code := waitForVerdict(sid, st, f.env(), &errOut, true)
	if code != 2 || !strings.Contains(errOut.String(), "FAILED") || f.now().Sub(start) > 30*time.Second {
		t.Fatalf("code=%d after %s: %q", code, f.now().Sub(start), errOut.String())
	}
}

func TestWaiterReadsTheOutputFileOfTheRecordedTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	f.isPushed = false
	start := f.now()
	own := repoTarget("/r", start.Add(-time.Minute))
	own.Background = true
	recorded := own
	recorded.BackgroundOutput = taskOutput(t, false, time.Time{})
	sessionWith(t, sid, recorded)
	f.answer = func(now time.Time, _ int) (core.Verdict, error) {
		if now.Sub(start) < 3*time.Minute { // well past the 90 s window of the hook's time
			return core.Verdict{State: "NOT-TRACKED"}, nil
		}
		return jobState("PASSED", now.UnixMilli()), nil
	}
	var errOut bytes.Buffer
	if code := waitForVerdict(sid, own, f.env(), &errOut, true); code != 2 || !strings.Contains(errOut.String(), "PASSED") {
		t.Fatalf("code=%d: %q", code, errOut.String())
	}
}
