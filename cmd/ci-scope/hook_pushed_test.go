// Tests the push hook: recording the target, and the waiter that wakes Claude Code with a verdict.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pushedInput(command, cwd string) hookInput {
	return hookInput{sessionID: sid, cwd: cwd, toolName: "Bash", command: command}
}

func TestPushedRecordsGitDashCAndCdFromNonGitCwd(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir() // not a git repository
	root, head := pushedRepo(t, filepath.Join(workspace, "CI Scope Swift"), true)
	for _, command := range []string{`git -C "CI Scope Swift" push`, `cd "CI Scope Swift" && git push`} {
		sessionWith(t, sid)
		f := newFakeHook(nil)
		if code := runHookPushed("codex", false, pushedInput(command, workspace), f.env(), &bytes.Buffer{}); code != 0 {
			t.Fatalf("%s: exit %d", command, code)
		}
		got := readSession(sid)
		if len(got) != 1 || got[0].RepositoryRoot != root || got[0].Head != head || got[0].Repository != "owner/repo" || got[0].PushedAt != f.now().UnixMilli() {
			t.Fatalf("%s: %+v", command, got)
		}
	}
}

func TestPushedIgnoresOtherCommandsAndNonRepositories(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	plain := t.TempDir()
	repo, _ := pushedRepo(t, t.TempDir(), true)
	for _, input := range []hookInput{pushedInput("git status", repo), pushedInput("git push", plain), {sessionID: sid, toolName: "Edit", command: "git push", cwd: repo}} {
		if code := runHookPushed("claude", false, input, newFakeHook(nil).env(), &bytes.Buffer{}); code != 0 || readSession(sid) != nil {
			t.Fatalf("%+v recorded", input)
		}
	}
}

func TestPushedSameHeadTwiceOnlyMovesPushedAt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), true)
	f := newFakeHook(nil)
	runHookPushed("codex", false, pushedInput("git push", root), f.env(), &bytes.Buffer{})
	if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { c[0].Blocks = 3; return c }); err != nil {
		t.Fatal(err)
	}
	f.advance(time.Minute)
	runHookPushed("codex", false, pushedInput("gh pr create --fill", root), f.env(), &bytes.Buffer{})
	got := readSession(sid)
	if len(got) != 1 || got[0].PushedAt != f.now().UnixMilli() || got[0].Blocks != 3 {
		t.Fatalf("%+v", got)
	}
}

func TestPushedFailedCommandStillRecordsAndWaits(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), true)
	in, ok := parseHookInput([]byte(`{"hook_event_name":"PostToolUseFailure","session_id":"` + sid + `","cwd":` + core.MustJSON(root) + `,"tool_name":"Bash","tool_input":{"command":"git push && gh pr create"},"error":"Exit code 1"}`))
	if !ok {
		t.Fatal("input")
	}
	f := newFakeHook(answerAlways(jobState("PASSED", 4)))
	var errOut bytes.Buffer
	if code := runHookPushed("claude", false, in, f.env(), &errOut); code != 2 || !strings.HasPrefix(errOut.String(), "CI Scope: PASSED") {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	if len(readSession(sid)) != 1 {
		t.Fatal("target not recorded")
	}
}

func TestPushedCommitNotOnRemoteDropsTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), false)
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	f.isPushed = false
	if code := runHookPushed("claude", false, pushedInput("git push", root), f.env(), &bytes.Buffer{}); code != 0 || len(readSession(sid)) != 0 {
		t.Fatalf("code=%d session=%+v", code, readSession(sid))
	}
}

func waiterRun(t *testing.T, f *fakeHook) (int, string) {
	t.Helper()
	sessionWith(t, sid, repoTarget("/repos/CI Scope Swift", f.now()))
	var errOut bytes.Buffer
	code := waitForVerdict(sid, repoTarget("/repos/CI Scope Swift", f.now()), f.env(), &errOut, false)
	return code, errOut.String()
}

func TestWaiterFinalVerdictWakesWithFullCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(func(now time.Time, calls int) (core.Verdict, error) {
		if calls < 10 {
			return core.Verdict{State: "NOT-TRACKED"}, nil // the job appears after 30 s
		}
		return jobState("FAILED", 7), nil
	})
	code, text := waiterRun(t, f)
	if code != 2 || !strings.HasPrefix(text, "CI Scope: FAILED") || !strings.Contains(text, "--repository owner/repo") || !strings.Contains(text, "--head "+testHead) {
		t.Fatalf("code=%d text=%q", code, text)
	}
	if again, _ := stopOnce(t, f); again != "" {
		t.Fatalf("stop showed the waiter's verdict again: %q", again)
	}
}

func TestWaiterNeedsOwnerSaysRerunThenWait(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	code, text := waiterRun(t, newFakeHook(answerAlways(jobState("NEEDS-OWNER", 7))))
	if code != 2 || !strings.Contains(text, "approve request #42") || !strings.Contains(text, "check reruns") || !strings.Contains(text, "(Bash timeout 600000 ms)") {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func TestWaiterSilentCases(t *testing.T) {
	cases := map[string]func(f *fakeHook) func(time.Time, int) (core.Verdict, error){
		"never appears": func(*fakeHook) func(time.Time, int) (core.Verdict, error) {
			return answerAlways(core.Verdict{State: "NOT-TRACKED"})
		},
		"server down 5 minutes": func(*fakeHook) func(time.Time, int) (core.Verdict, error) {
			return func(time.Time, int) (core.Verdict, error) { return core.Verdict{}, errors.New("down") }
		},
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			f := newFakeHook(nil)
			f.answer = answer(f)
			start := f.now()
			code, text := waiterRun(t, f)
			if code != 0 || text != "" || f.now().Sub(start) > 6*time.Minute {
				t.Fatalf("code=%d text=%q elapsed=%s", code, text, f.now().Sub(start))
			}
		})
	}
}

func TestWaiterNewerHeadDuringPauseStaysSilent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("CANCELLED", 3)))
	f.onSleep = func(d time.Duration) {
		if d == waiterPause { // the agent pushes a newer commit while the waiter pauses
			newer := repoTarget("/repos/CI Scope Swift", time.Unix(1_800_000_000, 0))
			newer.Head = strings.Repeat("c", 40)
			if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, newer) }); err != nil {
				t.Error(err)
			}
		}
	}
	if code, text := waiterRun(t, f); code != 0 || text != "" {
		t.Fatalf("stale verdict shown: code=%d text=%q", code, text)
	}
}

func TestWaiterMarkerWrittenDuringPauseStaysSilent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("PASSED", 3)))
	f.onSleep = func(d time.Duration) {
		if d == waiterPause {
			core.MarkShown(core.Target{}, jobState("PASSED", 3)) // the agent's own ci-scope wait printed it meanwhile
		}
	}
	if code, text := waiterRun(t, f); code != 0 || text != "" {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func TestWaiterNeverAppearsDropsTargetAfterNinetySeconds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	start := f.now()
	if code, _ := waiterRun(t, f); code != 0 || len(readSession(sid)) != 0 || f.now().Sub(start) < 90*time.Second || f.now().Sub(start) > 95*time.Second {
		t.Fatalf("code=%d session=%+v elapsed=%s", code, readSession(sid), f.now().Sub(start))
	}
}

func TestWaiterTimesOutAfterFiftyFiveMinutes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("RUNNING", 3)))
	start := f.now()
	code, text := waiterRun(t, f)
	if code != 2 || !strings.Contains(text, "is still running; run ci-scope wait --root '/repos/CI Scope Swift' --repository owner/repo --head "+testHead+" (Bash timeout 600000 ms)") || f.now().Sub(start) < waiterLimit {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func TestSecondPushReplacesFirstWaiter(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(jobState("RUNNING", 3)))
	f.realSleep = time.Millisecond
	first := repoTarget("/r", f.now())
	sessionWith(t, sid, first)
	done := make(chan int)
	go func() { done <- waitForVerdict(sid, first, f.env(), &bytes.Buffer{}, false) }()
	lockPath := filepath.Join(sessionsDir(), sid+"-"+targetKey(sessionTarget{Repository: "owner/repo"})+".wait")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) { // until the first waiter holds it
		if holder, _ := os.ReadFile(lockPath); string(holder) == first.Head {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first waiter never took the lock")
		}
	}
	second := first
	second.Head = strings.Repeat("d", 40)
	if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, second) }); err != nil {
		t.Fatal(err)
	}
	slow := newFakeHook(nil)
	slow.realSleep = 50 * time.Millisecond // 30 tries: 1.5 s for the first waiter to see the newer head
	lock := takeWaiterLock(sid, second, slow.env())
	if lock == nil {
		t.Fatal("second waiter did not get the lock")
	}
	defer func() { _ = lock.Close() }()
	if code := <-done; code != 0 {
		t.Fatalf("first waiter exit %d", code)
	}
	if again := takeWaiterLock(sid, second, f.env()); again != nil {
		t.Fatal("a waiter for the same head started twice")
	}
}

func TestCodexModeAndRecordOnlyDoNotWait(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), true)
	for _, mode := range []struct {
		client string
		record bool
	}{{"codex", false}, {"claude", true}} {
		f := newFakeHook(func(time.Time, int) (core.Verdict, error) { t.Error("waited"); return core.Verdict{}, nil })
		var errOut bytes.Buffer
		if code := runHookPushed(mode.client, mode.record, pushedInput("git push", root), f.env(), &errOut); code != 0 || errOut.Len() != 0 || len(readSession(sid)) != 1 {
			t.Fatalf("%+v: code=%d", mode, code)
		}
	}
}

func TestWaiterAndStopRaceShowOnce(t *testing.T) {
	for range 20 {
		t.Setenv("HOME", t.TempDir())
		f := newFakeHook(answerAlways(jobState("PASSED", 3)))
		sessionWith(t, sid, repoTarget("/r", f.now()))
		var waiterOut, stopOut bytes.Buffer
		done := make(chan struct{})
		go func() {
			deliverVerdict(sid, repoTarget("/r", f.now()), jobState("PASSED", 3), f.env(), &waiterOut)
			close(done)
		}()
		runHookStop(hookInput{sessionID: sid}, f.env(), &stopOut)
		<-done
		var reply map[string]any
		shown := strings.Count(waiterOut.String(), "CI Scope: PASSED")
		if stopOut.Len() > 0 && json.Unmarshal(stopOut.Bytes(), &reply) == nil {
			shown += strings.Count(core.StringValue(reply["reason"]), "CI Scope: PASSED")
		}
		if shown != 1 {
			t.Fatalf("shown %d times", shown)
		}
	}
}

func TestHooksWithoutHomeWriteNothing(t *testing.T) {
	t.Setenv("HOME", "")
	dir := t.TempDir()
	t.Chdir(dir)
	root, _ := pushedRepo(t, filepath.Join(dir, "repo"), true)
	for _, args := range [][]string{{"pushed", "--agent", "codex"}, {"stop"}} {
		input := `{"session_id":"` + sid + `","cwd":` + core.MustJSON(root) + `,"tool_name":"Bash","tool_input":{"command":"git push"}}`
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

func TestPushedCrashDoesNotWake(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(nil)
	env := f.env()
	env.now = func() time.Time { panic("recording") }
	var errOut strings.Builder
	root, _ := pushedRepo(t, t.TempDir(), true)
	if code := runHookPushed("claude", false, pushedInput("git push", root), env, &errOut); code != 0 || errOut.Len() != 0 {
		t.Fatalf("code=%d errOut=%q", code, errOut.String())
	}
}
