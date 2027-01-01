// Tests what is left when something around a command fails.
package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"
)

func init() {
	// panics has a line hook that panics.
	helpers["panics"] = func([]string) {
		spec := shell("echo $$; exec sleep 60")
		spec.Line = func(text string) *Event {
			fmt.Println(text)
			panic("the hook failed")
		}
		Run(context.Background(), spec)
	}
	// unreadable loses its descriptor of the output while the command runs.
	helpers["unreadable"] = func([]string) {
		spec := shell("echo started; sleep 0.2")
		spec.Line = func(string) *Event {
			for fd := 3; fd < 100; fd++ {
				var info syscall.Stat_t
				if syscall.Fstat(fd, &info) == nil && info.Mode&syscall.S_IFMT == syscall.S_IFREG && info.Nlink == 0 {
					_ = syscall.Close(fd)
				}
			}
			return nil
		}
		got := Run(context.Background(), spec)
		fmt.Print(got.Code, " ", got.Ended, " ", got.Output)
		os.Exit(0)
	}
}

func TestAPanicOfTheHookLeavesNoCommand(t *testing.T) {
	t.Parallel()
	cmd, told := helper(t, "panics"), strings.Builder{}
	cmd.Stderr = &told
	out, err := cmd.Output()
	id, wrong := strconv.Atoi(strings.TrimSpace(string(out)))
	if exitOf(err) != 2 || !strings.Contains(told.String(), "panic: the hook failed") || wrong != nil {
		t.Fatalf("%q, %v, %s", out, err, told.String())
	}
	t.Cleanup(func() { _ = syscall.Kill(id, syscall.SIGKILL) })
	eventually(t, "the command is gone", func() bool { return gone(id) })
}

func TestAnOutputThatCannotBeReadIsNoPass(t *testing.T) {
	t.Parallel()
	out, err := helper(t, "unreadable").Output()
	if err != nil || !strings.HasPrefix(string(out), "127 failed cannot read the output of echo started: ") {
		t.Errorf("%q, %v", out, err)
	}
}

// TestACommandThatCannotBeKilledDoesNotHoldTheRun: a command of another user, as `sudo …` starts one.
func TestACommandThatCannotBeKilledDoesNotHoldTheRun(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	limit, id := real(), 0
	limit.kill = func(group int) error { id = group; return syscall.EPERM }
	spec := shell("echo started; exec sleep 60")
	spec.Line = func(string) *Event { stop(); return nil }
	got := run(ctx, spec, limit)
	expect(t, got, 127, KilledTime, "cannot stop echo started: context canceled")
	if id == 0 { // never signal group 0: it is this one
		t.Fatal("nobody tried to kill the command")
	}
	stillThere := func() {
		t.Helper()
		// os/exec kills it inputDelay after the stop: on a slow machine that may be before this line
		if err := kill(id); err != nil && time.Since(got.Started) < inputDelay {
			t.Errorf("the command is not there any more: %v", err)
		}
	}
	stillThere()

	limit.capture = 5
	got = run(t.Context(), shell("echo started; exec sleep 60"), limit)
	expect(t, got, -9, KilledSize, "cannot stop echo started: the output passed the capture limit")
	stillThere()
}

// TestAKillThatMissesTheCommandDoesNotHoldTheRun: it reached another process of the group.
func TestAKillThatMissesTheCommandDoesNotHoldTheRun(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	limit, id := real(), 0
	limit.kill = func(group int) error { id = group; return nil }
	spec := shell("echo started; exec sleep 60")
	spec.Line = func(string) *Event { stop(); return nil }
	expect(t, run(ctx, spec, limit), 127, KilledTime, "cannot stop echo started: context canceled")
	if id != 0 {
		_ = kill(id)
	}
}

// TestAHoleInTheOutputDoesNotHoldTheRun: one written byte makes a file of 1 TiB.
func TestAHoleInTheOutputDoesNotHoldTheRun(t *testing.T) {
	t.Parallel()
	spec := Spec{Argv: []string{"python3", "-c", "import os; print('one', flush=True); os.lseek(1, 1 << 40, 0); os.write(1, b'x')"}}
	lines := 0
	spec.Line = func(string) *Event { lines++; return nil }
	if got := Run(t.Context(), spec); lines != 1 || got.Finished.Sub(got.Started) > 20*time.Second {
		t.Errorf("%d lines, %s after %v", lines, got.Ended, got.Finished.Sub(got.Started))
	}
}

func TestAGrowingOutputIsReadUpToItsSize(t *testing.T) {
	t.Parallel()
	file, err := os.OpenFile(t.TempDir()+"/output", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	lines := 0
	more := func(string) {
		if lines++; lines < 1000 {
			if _, err := file.WriteString("more\n"); err != nil {
				t.Error(err)
			}
		}
	}
	more("")
	sink := capture{file: file, line: more}
	if sink.read(maxCapture); lines != 2 {
		t.Errorf("%d lines in one look", lines-1)
	}
}

// TestAKilledCommandWhoseInputIsHeld: a process in a session of its own still has the input of the killed command.
func TestAKilledCommandWhoseInputIsHeld(t *testing.T) {
	t.Parallel()
	const script = `import subprocess, time
print(subprocess.Popen(["sleep", "60"], start_new_session=True).pid, flush=True)
time.sleep(60)`
	spec := Spec{Argv: []string{"python3", "-c", script}, Stdin: bytes.NewReader(make([]byte, 1<<20))} // more than a pipe holds
	limit := real()
	limit.capture = 1
	got := run(t.Context(), spec, limit)
	left, err := strconv.Atoi(strings.TrimSpace(got.Output))
	if err != nil || got.Code != -9 || got.Ended != KilledSize {
		t.Fatalf("%+v", got)
	}
	if err := syscall.Kill(left, syscall.SIGKILL); err != nil {
		t.Errorf("the process that holds the input is gone: %v", err)
	}
}

func TestAnInputThatCannotBeReadIsNoPass(t *testing.T) {
	t.Parallel()
	broken := io.MultiReader(strings.NewReader("half\n"), iotest.ErrReader(errors.New("disk error")))
	expect(t, Run(t.Context(), Spec{Argv: []string{"/bin/cat"}, Stdin: broken}), 127, Failed, "cannot read the input of cat: disk error")
}

func TestTheOutputHasNoNameWhileTheCommandRuns(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("TMPDIR", folder)
	expect(t, Run(t.Context(), Spec{Argv: []string{"/bin/ls", "-A", folder}}), 0, OK, "")
}

func TestAProgramIsFoundWithoutAPath(t *testing.T) {
	t.Setenv("PATH", "")
	if err := os.Unsetenv("PATH"); err != nil {
		t.Fatal(err)
	}
	expect(t, Run(t.Context(), Spec{Argv: []string{"ls", "/dev/null"}}), 0, OK, "/dev/null\n")
}

func TestOnlyAStopWaitsForACommandThatIsStarting(t *testing.T) {
	t.Parallel()
	g := groups{ids: map[int]bool{}}
	g.starting.RLock() // another command is being started
	cmd := exec.CommandContext(t.Context(), "true")
	if err := g.start(cmd); err != nil {
		t.Fatal(err)
	}
	g.forget(cmd.Process.Pid)
	if err := cmd.Wait(); err != nil || len(g.ids) != 0 {
		t.Error(err, g.ids)
	}

	stopped, running := make(chan struct{}), exec.CommandContext(t.Context(), "sleep", "60")
	running.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := g.start(running); err != nil {
		t.Fatal(err)
	}
	go func() { g.stop(); close(stopped) }()
	if err := running.Wait(); exitCode(running.ProcessState) != -9 { // at once, not after the slow start
		t.Error(err)
	}
	select {
	case <-stopped:
		t.Error("the stop did not wait for the command that is starting")
	default:
	}
	g.starting.RUnlock()
	<-stopped
	if g.starting.TryRLock() || g.returning.TryRLock() {
		t.Error("after a stop a command can start or a Run can return")
	}
}

func TestLabelsOfDots(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"..": "..", "..py": "..py", ".x.py": ".x", "a..py": "a."} { // as Python
		if got := Label([]string{"python3", name}); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

func TestAStepIsRedacted(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	spec := shell(`echo '::ci-scope-progress::{"step":"token=abc /Users/me/x"}'`)
	spec.Activity = &out
	Run(t.Context(), spec)
	if got := events(t, out.text.String()); len(got) != 2 || got[1]["step"] != "[REDACTED] [REDACTED_PATH]" {
		t.Errorf("%v", got)
	}
}

func TestACommandThatEndsBeforeTheKillKeepsItsResult(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	limit := real()
	limit.kill = func(int) error { return syscall.ESRCH }
	spec := shell("echo started; sleep 0.3")
	spec.Line = func(string) *Event { stop(); return nil }
	expect(t, run(ctx, spec, limit), 0, OK, "started\n")
}

func TestALongRedrawnBarDoesNotPushTheOutputOut(t *testing.T) {
	t.Parallel()
	script := "print('real'); print('building %100d\\r' % 0 * 1000 + 'done')"
	expect(t, Run(t.Context(), Spec{Argv: []string{"python3", "-c", script}}), 0, OK, "real\ndone\n")
}

func TestAProgramIsFoundInThisProcessesPath(t *testing.T) {
	ours, given := t.TempDir(), t.TempDir()
	for folder, text := range map[string]string{ours: "ours", given: "given"} {
		if err := os.WriteFile(folder+"/ci-scope-tool", []byte("#!/bin/sh\necho "+text+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", ours)
	expect(t, Run(t.Context(), Spec{Argv: []string{"ci-scope-tool"}, Env: []string{"PATH=" + given}}), 0, OK, "ours\n")
}
