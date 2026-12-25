// Tests how a command ends, what is kept of its output and what it is given.
package command

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func shell(script string) Spec { return Spec{Argv: []string{"/bin/sh", "-c", script}, Check: "check"} }

// short is the real limits with a shorter wait for a pipe that stays open.
func short() limits { return limits{maxCapture, timeLimit, 300 * time.Millisecond, time.AfterFunc} }

func expect(t *testing.T, got Outcome, code int, ended, output string) {
	t.Helper()
	if got.Code != code || got.Ended != ended || got.Output != output {
		t.Errorf("exit %d, %s, output %.300q; want %d, %s, %q", got.Code, got.Ended, got.Output, code, ended, output)
	}
}

func gone(process int) bool { return errors.Is(syscall.Kill(process, 0), syscall.ESRCH) }

// eventually waits for something other processes do.
func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still not: " + what)
		}
	}
}

func TestTheExitCodeAndTheOutputAreReturned(t *testing.T) {
	t.Parallel()
	for script, want := range map[string]Outcome{
		"echo a; echo b >&2; echo c":         {Code: 0, Ended: OK, Output: "a\nb\nc\n"},
		"echo the end; exit 3":               {Code: 3, Ended: Failed, Output: "the end\n"},
		"echo x; exit 127":                   {Code: 127, Ended: Failed, Output: "x\n"},
		"kill -TERM $$":                      {Code: -15, Ended: Failed},
		"kill -KILL $$":                      {Code: -9, Ended: Failed}, // not by this package
		`printf 'a\303\r\n1\r2\r\nlast\377'`: {Code: 0, Ended: OK, Output: "a\uFFFD\r\n2\r\nlast\uFFFD"},
	} {
		before := time.Now()
		got := Run(t.Context(), shell(script))
		expect(t, got, want.Code, want.Ended, want.Output)
		if got.Started.Before(before) || got.Finished.Before(got.Started) || got.Finished.After(time.Now()) {
			t.Errorf("%s: from %v to %v", script, got.Started, got.Finished)
		}
	}
}

func TestOnlyTheEndOfTheOutputIsKept(t *testing.T) {
	t.Parallel()
	got := Run(t.Context(), shell("head -c 1000000 /dev/zero | tr '\\0' 'a'; printf 'é\\nthe end\\n'"))
	expect(t, got, 0, OK, strings.Repeat("a", maxOutput-10)+"é\nthe end\n")
}

func TestACommandRunsInItsFolder(t *testing.T) {
	t.Parallel()
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, Run(t.Context(), Spec{Argv: []string{"/bin/pwd", "-P"}, Dir: folder}), 0, OK, folder+"\n")
}

func TestAFloodIsStoppedAtTheCaptureLimit(t *testing.T) {
	t.Parallel()
	got := Run(t.Context(), shell("head -c 73400320 /dev/zero; sleep 60; echo survived")) // 70 MiB
	expect(t, got, -9, KilledSize, strings.Repeat("\x00", maxOutput))
	if took := got.Finished.Sub(got.Started); took > 50*time.Second {
		t.Errorf("killed only after %v", took)
	}
}

func TestTheCaptureLimitIsExact(t *testing.T) {
	t.Parallel()
	limit := short()
	limit.capture = 1000
	expect(t, run(t.Context(), shell("head -c 1000 /dev/zero; sleep 0.3"), limit), 0, OK, strings.Repeat("\x00", 1000))
	if got := run(t.Context(), shell("head -c 1001 /dev/zero; sleep 60"), limit); got.Ended != KilledSize {
		t.Errorf("one byte more: %s", got.Ended)
	}
}

func TestTheCaptureLimitIsNotForOtherFiles(t *testing.T) {
	t.Parallel()
	limit := short()
	limit.capture = 1000
	spec := shell("head -c 100000 /dev/zero > big && echo done")
	spec.Dir = t.TempDir()
	expect(t, run(t.Context(), spec, limit), 0, OK, "done\n")
}

func TestATimeoutKillsTheWholeGroup(t *testing.T) {
	t.Parallel()
	limit := short()
	limit.timeout = time.Second
	child := 0
	spec := shell("sleep 3600 & echo $!; wait")
	spec.Line = func(text string) *Event {
		child, _ = strconv.Atoi(text)
		return nil
	}
	expect(t, run(t.Context(), spec, limit), 127, KilledTime, "command timed out after 1 seconds: sleep")
	if child == 0 {
		t.Fatal("the child was not seen")
	}
	eventually(t, "the child is gone", func() bool { return gone(child) })
}

func TestTheTimeLimitIsHalfAnHour(t *testing.T) {
	t.Parallel()
	expired, asked := make(chan func(), 1), time.Duration(0)
	limit := limits{maxCapture, timeLimit, pipeDelay, func(wait time.Duration, end func()) *time.Timer {
		asked = wait
		expired <- end
		return time.NewTimer(time.Hour)
	}}
	spec := shell("echo started; exec sleep 3600")
	spec.Line = func(string) *Event { (<-expired)(); return nil }
	expect(t, run(t.Context(), spec, limit), 127, KilledTime, "command timed out after 1800 seconds: echo started")
	if asked != 30*time.Minute {
		t.Errorf("limit %v", asked)
	}
}

func TestAProcessThatKeepsTheOutputOpenDoesNotHoldTheRun(t *testing.T) {
	t.Parallel()
	got := run(t.Context(), shell("sleep 60 & echo $!"), short())
	left, err := strconv.Atoi(strings.TrimSpace(got.Output))
	if err != nil {
		t.Fatalf("%+v", got)
	}
	defer func() { _ = syscall.Kill(left, syscall.SIGKILL) }()
	if took := got.Finished.Sub(got.Started); got.Ended != OK || took < 300*time.Millisecond || took > 30*time.Second {
		t.Errorf("%s after %v", got.Ended, took)
	}
}

func TestTheEndOfTheContextKillsTheCommand(t *testing.T) {
	t.Parallel()
	deadline, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	expect(t, Run(deadline, shell("exec sleep 60")), 127, KilledTime, "command stopped (context deadline exceeded): exec sleep")

	cancelled, cancel := context.WithCancel(t.Context())
	spec := shell("echo started; exec sleep 60")
	spec.Line = func(string) *Event { cancel(); return nil }
	expect(t, Run(cancelled, spec), 127, KilledTime, "command stopped (context canceled): echo started")

	mark := filepath.Join(t.TempDir(), "ran")
	expect(t, Run(cancelled, Spec{Argv: []string{"touch", mark}}), 127, KilledTime, "command stopped (context canceled): touch")
	if _, err := os.Stat(mark); err == nil {
		t.Error("a command started after its context ended")
	}
}

func TestACommandThatCannotStart(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	plain := filepath.Join(folder, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		spec Spec
		want string
	}{
		{Spec{Argv: []string{"definitely-not-a-program-xyz"}}, `cannot start "definitely-not-a-program-xyz": executable file not found in $PATH`},
		{Spec{Argv: []string{"/no/such/program", "x"}}, `cannot start "/no/such/program": no such file or directory`},
		{Spec{Argv: []string{plain}, Dir: folder}, `cannot start "` + plain + `": permission denied`},
		{Spec{Argv: []string{"/bin/sh", "-c", "true"}, Dir: folder + "/none"}, `cannot start "/bin/sh": stat ` + folder + `/none: no such file or directory`},
		{Spec{}, "cannot start a command without a program"},
	} {
		expect(t, Run(t.Context(), row.spec), 127, NotStarted, row.want)
	}
}

func TestNoRoomForTheOutput(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("TMPDIR", folder+"/none")
	got := Run(t.Context(), shell("touch "+folder+"/ran"))
	if _, err := os.Stat(folder + "/ran"); err == nil || got.Code != 127 || got.Ended != NotStarted || !strings.HasPrefix(got.Output, "cannot start touch: ") {
		t.Errorf("%+v", got)
	}
	t.Setenv("TMPDIR", folder)
	Run(t.Context(), shell("echo x"))
	if left, err := os.ReadDir(folder); err != nil || len(left) > 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
}

func TestInput(t *testing.T) {
	t.Parallel()
	cat := []string{"/bin/cat"}
	expect(t, Run(t.Context(), Spec{Argv: cat}), 0, OK, "")
	expect(t, Run(t.Context(), Spec{Argv: cat, Stdin: strings.NewReader("prompt\n")}), 0, OK, "prompt\n")
	unread := Spec{Argv: []string{"/usr/bin/true"}, Stdin: bytes.NewReader(make([]byte, 1<<20))}
	expect(t, Run(t.Context(), unread), 0, OK, "")
}

func TestTheGivenEnvironmentIsExact(t *testing.T) {
	t.Setenv("KEEP", "1")
	list := []string{"/usr/bin/env"}
	expect(t, Run(t.Context(), Spec{Argv: list, Env: []string{"A=1", "GIT_DIR=/x"}, Activity: io.Discard}), 0, OK, "A=1\nGIT_DIR=/x\n")
	expect(t, Run(t.Context(), Spec{Argv: list, Env: []string{}}), 0, OK, "")
}

func TestACheckDoesNotSeeTheRepositoryOfAGitHook(t *testing.T) {
	names := strings.Fields(`GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR GIT_DIR GIT_GRAFT_FILE GIT_IMPLICIT_WORK_TREE
		GIT_INDEX_FILE GIT_INTERNAL_SUPER_PREFIX GIT_NO_REPLACE_OBJECTS GIT_OBJECT_DIRECTORY GIT_PREFIX
		GIT_REPLACE_REF_BASE GIT_SHALLOW_FILE GIT_WORK_TREE`)
	if len(names) != 13 {
		t.Fatal(len(names))
	}
	for _, name := range names {
		t.Setenv(name, "/somewhere/.git")
	}
	t.Setenv("KEEP", "1")
	t.Setenv("GIT_AUTHOR_NAME", "kept too")
	got := Run(t.Context(), Spec{Argv: []string{"/usr/bin/env"}})
	lines := strings.Split(got.Output, "\n")
	if strings.Contains(got.Output, "/somewhere") || !slices.Contains(lines, "KEEP=1") || !slices.Contains(lines, "GIT_AUTHOR_NAME=kept too") {
		t.Errorf("%s", got.Output)
	}
}

func TestToolsReportProgressOnlyWhileListenedTo(t *testing.T) {
	t.Parallel()
	cargo, pytest := []string{"cargo", "test"}, []string{"/bin/sh", "-c", "python3 -m pytest tests"}
	bar := []string{"CARGO_TERM_PROGRESS_WHEN=always", "CARGO_TERM_PROGRESS_WIDTH=200"}
	for name, row := range map[string]struct {
		spec Spec
		base []string
		want []string // after base
	}{
		"nobody listens":  {Spec{Argv: pytest, Scripts: "/g"}, []string{"A=1"}, nil},
		"cargo":           {Spec{Argv: cargo, Scripts: "/g", Activity: io.Discard}, []string{"A=1"}, bar},
		"cargo's own":     {Spec{Argv: cargo, Activity: io.Discard}, []string{"CARGO_TERM_PROGRESS_WHEN=never"}, bar[1:]},
		"pytest":          {Spec{Argv: pytest, Scripts: "/g", Activity: io.Discard}, nil, append(slices.Clone(bar), "CI_SCOPE_PYTEST_PROGRESS=1", "PYTHONPATH=/g", "PYTEST_ADDOPTS=-p ci_scope_pytest_progress")},
		"pytest's own":    {Spec{Argv: pytest, Scripts: "/g", Activity: io.Discard}, []string{"PYTHONPATH=/a:/b", "PYTEST_ADDOPTS=-q"}, append(slices.Clone(bar), "CI_SCOPE_PYTEST_PROGRESS=1", "PYTHONPATH=/g:/a:/b", "PYTEST_ADDOPTS=-q -p ci_scope_pytest_progress")},
		"no gates folder": {Spec{Argv: pytest, Activity: io.Discard}, nil, bar},
	} {
		if got := environment(row.spec, row.base); !slices.Equal(got, append(slices.Clone(row.base), row.want...)) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestTheHookSeesEveryFinishedLine(t *testing.T) {
	t.Parallel()
	var got []string
	spec := shell(`printf 'a\r\nbar 1\rbar 2\r\303\251\377\n'; head -c 70000 /dev/zero; printf '\nlast\nunfinished'`)
	spec.Line = func(text string) *Event { got = append(got, text); return nil }
	Run(t.Context(), spec)
	want := []string{"a", "", "bar 1", "bar 2", "é\uFFFD", strings.Repeat("\x00", maxLine), "last"}
	if !slices.Equal(got, want) {
		t.Errorf("%.200q", got)
	}
}

func TestASlowHookLosesNothing(t *testing.T) {
	t.Parallel()
	seen := 0
	spec := shell("seq 1 200000; echo end")
	spec.Line = func(string) *Event {
		if seen++; seen%20000 == 0 {
			time.Sleep(20 * time.Millisecond)
		}
		return nil
	}
	if got := Run(t.Context(), spec); seen != 200001 || got.Ended != OK || !strings.HasSuffix(got.Output, "200000\nend\n") {
		t.Errorf("%d lines, %s, output ends %q", seen, got.Ended, got.Output[max(0, len(got.Output)-20):])
	}
}

// syncBuffer is an activity writer that many commands may share.
type syncBuffer struct {
	mu     sync.Mutex
	text   strings.Builder
	writes int
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writes++
	return b.text.Write(data)
}
