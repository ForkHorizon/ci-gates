// Tests what is kept and read of a command's output, and its limit.
package command

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestOnlyTheEndOfTheOutputIsKept(t *testing.T) {
	t.Parallel()
	got := Run(t.Context(), shell("head -c 1000000 /dev/zero | tr '\\0' 'a'; printf 'é\\nthe end\\n'"))
	expect(t, got, 0, OK, strings.Repeat("a", maxOutput-10)+"é\nthe end\n")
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
	limit := real()
	limit.capture = 1000
	expect(t, run(t.Context(), shell("head -c 1000 /dev/zero; sleep 0.3"), limit), 0, OK, strings.Repeat("\x00", 1000))
	if got := run(t.Context(), shell("head -c 1001 /dev/zero; sleep 60"), limit); got.Ended != KilledSize {
		t.Errorf("one byte more: %s", got.Ended)
	}
}

func TestTheCaptureLimitIsNotForOtherFiles(t *testing.T) {
	t.Parallel()
	limit := real()
	limit.capture = 1000
	spec := shell("head -c 100000 /dev/zero > big && echo done")
	spec.Dir = t.TempDir()
	expect(t, run(t.Context(), spec, limit), 0, OK, "done\n")
}

func TestTheOutputIsARegularFile(t *testing.T) {
	t.Parallel()
	expect(t, Run(t.Context(), shell("test -f /dev/fd/1 && test -f /dev/fd/2 && echo files")), 0, OK, "files\n")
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

func TestTheHookSeesEveryFinishedLine(t *testing.T) {
	t.Parallel()
	var got []string
	spec := shell(`printf 'a\r\nbar 1\rbar 2\r\303\251\377\n'; head -c 9000000 /dev/zero; printf '\nlast\nunfinished'`)
	spec.Line = func(text string) *Event { got = append(got, text); return nil }
	Run(t.Context(), spec)
	want := []string{"a", "", "bar 1", "bar 2", "é\uFFFD", strings.Repeat("\x00", 8<<20), "last"}
	if !slices.Equal(got, want) {
		t.Errorf("%d lines, %.200q", len(got), got)
	}
}

func TestASlowHookLosesNothing(t *testing.T) {
	t.Parallel()
	seen := 0
	spec := shell("seq 1 200000; echo end")
	spec.Line = func(string) *Event {
		if seen++; seen == 1 {
			time.Sleep(time.Second) // the command has ended long before
		}
		return nil
	}
	if got := Run(t.Context(), spec); seen != 200001 || got.Ended != OK || !strings.HasSuffix(got.Output, "200000\nend\n") {
		t.Errorf("%d lines, %s, output ends %q", seen, got.Ended, got.Output[max(0, len(got.Output)-20):])
	}
}

func TestASlowHookDoesNotHoldUpTheCaptureLimit(t *testing.T) {
	t.Parallel()
	spec := shell("echo $$; head -c 2000000 /dev/zero; exec sleep 60")
	spec.Line = func(text string) *Event {
		id, _ := strconv.Atoi(text)
		for end := time.Now().Add(20 * time.Second); syscall.Kill(id, 0) == nil; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Error("the command runs on while the hook is busy")
				return nil
			}
		}
		return nil
	}
	if got := run(t.Context(), spec, limits{1 << 20, time.Minute, time.AfterFunc, kill}); got.Ended != KilledSize {
		t.Error(got.Ended)
	}
}
