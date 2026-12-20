//go:build darwin || linux || freebsd

// Tests pushes that Claude Code moved to the background after its Bash timeout: followed until the client's
// background command ends, and judged from that end on.
package hook

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// taskOutput writes a client background output file; ended appends the exit line, its last write at endedAt.
func taskOutput(t *testing.T, ended bool, endedAt time.Time) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "task.output")
	text := "CI Scope: PASSED — 7 of 7 checks passed\n"
	if ended {
		text += "To github.com:owner/repo.git\n   1111111..2222222  main -> main\n\n[exited with code 0]\n"
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if ended {
		if err := os.Chtimes(path, endedAt, endedAt); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func endTask(t *testing.T, path string, at time.Time) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\n[exited with code 0]\n")
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestTimedOutBashCallIsReadAsBackgroundPush(t *testing.T) {
	in, ok := parseHookInput([]byte(`{"session_id":"s","tool_input":{"command":"git push"},"tool_response":{"stdout":"","backgroundTaskId":"bft7jdnrg","backgroundOutputPath":"/tmp/x/tasks/bft7jdnrg.output","timedOutAfterMs":120000}}`))
	if !ok || !in.background || in.backgroundOutput != "/tmp/x/tasks/bft7jdnrg.output" {
		t.Fatalf("%+v", in)
	}
	in, _ = parseHookInput([]byte(`{"tool_input":{"command":"git push"},"tool_response":{"backgroundTaskId":"b1","backgroundOutputPath":"tasks/b1.output"}}`))
	if !in.background || in.backgroundOutput != "" {
		t.Fatalf("relative output path kept: %+v", in)
	}
	for _, raw := range []string{
		`{"tool_input":{"command":"git push"},"tool_response":{"stdout":"done","backgroundOutputPath":"/tmp/o"}}`,
		`{"tool_input":{"command":"git push"},"tool_response":"Exit code 0"}`, // Codex sends text
	} {
		if in, ok := parseHookInput([]byte(raw)); !ok || in.background || in.backgroundOutput != "" {
			t.Fatalf("%s: %+v", raw, in)
		}
	}
}

// The incident of task-pack 010: the push went to the background, the turn ended before it landed, and the
// Stop hook dropped the target as not pushed, so no waiter and no stop followed the check.
func TestStopKeepsTargetQuietlyWhileClientBackgroundPushRuns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	f.isPushed = false // the pre-push gate is still running
	st := repoTarget("/r", f.now().Add(-3*time.Minute))
	st.Background, st.BackgroundOutput = true, taskOutput(t, false, time.Time{})
	sessionWith(t, sid, st)
	if reason, reply := stopOnce(t, f); reason != "" || reply != nil {
		t.Fatalf("blocked or noted while the push runs: %q %v", reason, reply)
	}
	if s := readSession(sid); len(s) != 1 || s[0].Blocks != 0 {
		t.Fatalf("target lost or counted: %+v", s)
	}
}

func TestStopJudgesEndedBackgroundPushFromItsEnd(t *testing.T) {
	for _, pushed := range []bool{true, false} {
		t.Setenv("HOME", t.TempDir())
		f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
		f.isPushed = pushed
		st := repoTarget("/r", f.now().Add(-4*time.Minute)) // the hook ran long before the push ended
		st.Background, st.BackgroundOutput = true, taskOutput(t, true, f.now().Add(-10*time.Second))
		sessionWith(t, sid, st)
		reason, _ := stopOnce(t, f)
		switch kept := len(readSession(sid)) == 1; {
		case pushed && (!strings.Contains(reason, "not registered") || !kept): // landed 10 s ago: the job may still come
			t.Fatalf("pushed: %q kept=%v", reason, kept)
		case !pushed && (reason != "" || kept): // ended and not on the remote: the push failed
			t.Fatalf("failed push: %q kept=%v", reason, kept)
		}
	}
}

func TestStopFallsBackWhenBackgroundOutputCannotTell(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	f.isPushed = false
	running := taskOutput(t, false, time.Time{})
	for _, c := range []struct {
		path string
		age  time.Duration
	}{{fifo, 3 * time.Minute}, {"/nonexistent/task.output", 3 * time.Minute}, {running, waiterLimit + time.Minute}} {
		st := repoTarget("/r", f.now().Add(-c.age))
		st.Background, st.BackgroundOutput = true, c.path
		sessionWith(t, sid, st)
		done := make(chan struct{})
		go func() { defer close(done); stopOnce(t, f) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the Stop hook hung", c.path)
		}
		if s := readSession(sid); len(s) != 0 { // past the 90 s window and not on the remote: dropped as before
			t.Fatalf("%s: %+v", c.path, s)
		}
	}
}

func TestKilledOrSilentBackgroundCommandCountsAsEnded(t *testing.T) {
	for _, text := range []string{"Enumerating objects: 3\n\n[killed]\n", "[exited with code 0]\n"} {
		t.Setenv("HOME", t.TempDir())
		f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
		f.isPushed = false
		path := filepath.Join(t.TempDir(), "task.output")
		at := f.now().Add(-10 * time.Second)
		if os.WriteFile(path, []byte(text), 0600) != nil || os.Chtimes(path, at, at) != nil {
			t.Fatal("cannot write the output file")
		}
		st := repoTarget("/r", f.now().Add(-4*time.Minute))
		st.Background, st.BackgroundOutput = true, path
		if running, ended := backgroundPush(st, f.now()); running || !ended.Equal(at) {
			t.Fatalf("%q: running=%v ended=%v", text, running, ended)
		}
		sessionWith(t, sid, st)
		if reason, _ := stopOnce(t, f); reason != "" || len(readSession(sid)) != 0 { // ended, not on the remote
			t.Fatalf("%q: %q %+v", text, reason, readSession(sid))
		}
	}
}

func TestRepushOfSameHeadKeepsOnlyItsOwnOutputFile(t *testing.T) {
	old := repoTarget("/r", time.Unix(1_800_000_000, 0))
	old.Background, old.BackgroundOutput = true, "/tmp/old.output"
	for _, again := range []sessionTarget{repoTarget("/r", time.Unix(1_800_000_100, 0)), {RepositoryRoot: "/r", Repository: "owner/repo", Head: testHead, PushedAt: 1_800_000_100_000, Background: true}} {
		if got := recordTarget([]sessionTarget{old}, again); len(got) != 1 || got[0].BackgroundOutput != "" || !got[0].Background {
			t.Fatalf("%+v: %+v", again, got)
		}
	}
	again := repoTarget("/r", time.Unix(1_800_000_100, 0))
	again.Background, again.BackgroundOutput = true, "/tmp/new.output"
	if got := recordTarget([]sessionTarget{old}, again); len(got) != 1 || got[0].BackgroundOutput != "/tmp/new.output" {
		t.Fatalf("own file: %+v", got)
	}
}

func TestEarlierCommandsEndedFileSaysNothingOfANewPush(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	f.isPushed = false // "git push --force &" is still running
	st := repoTarget("/r", f.now().Add(-5*time.Second))
	st.Background, st.BackgroundOutput = true, taskOutput(t, true, f.now().Add(-time.Minute))
	if running, ended := backgroundPush(st, f.now()); running || !ended.IsZero() {
		t.Fatalf("running=%v ended=%v", running, ended)
	}
	sessionWith(t, sid, st)
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "not registered") || len(readSession(sid)) != 1 {
		t.Fatalf("%q %+v", reason, readSession(sid))
	}
}
func TestOnlyTheLastLineEndsABackgroundCommand(t *testing.T) {
	for text, want := range map[string]bool{
		"out\n\n[exited with code 0]\n":                          true,
		"out\n\n[exited with code 0]\n\n[exited with code 0]\n":  true, // the client sometimes writes it twice
		"[exited with code 137]\n":                               true,
		"out\n\n[killed]\n":                                      true,
		"cat t.output\n[exited with code 0]\nstill pushing...\n": false, // quoted by the running command
		"out\n[exited with code ]\n":                             false,
		"out\n[exited with code 0] more\n":                       false,
		"":                                                       false,
	} {
		if got := endLine([]byte(text)); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
	// Explicit background runs (run_in_background, Ctrl+B) name their task and file without a timeout.
	in, _ := parseHookInput([]byte(`{"tool_input":{"command":"git push","run_in_background":true},"tool_response":{"backgroundTaskId":"b1","backgroundOutputPath":"/tmp/b1.output","backgroundedByUser":true}}`))
	if !in.background || in.backgroundOutput != "/tmp/b1.output" {
		t.Fatalf("%+v", in)
	}
}

// A same-head push sent to the background while the first waiter runs: the second hook loses the waiter lock,
// so the running waiter must read the output file from the session's target, not from its own copy.
