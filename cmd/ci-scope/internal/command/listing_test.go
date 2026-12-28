// Tests what is special about a command that lists tests: its two outputs, its limits and what it leaves behind.
package command

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func init() {
	// lists is stopped while its listing runs.
	helpers["lists"] = func(args []string) {
		StopOnSignal()
		List(context.Background(), Spec{Dir: filepath.Dir(args[0])}, "sleep 60 & echo $! > tmp; mv tmp child; wait")
	}
}

func TestAListingHasItsStdoutApart(t *testing.T) {
	t.Parallel()
	var lines []string
	spec := Spec{Line: func(text string) *Event { lines = append(lines, text); return nil }}
	got, stdout := List(t.Context(), spec, "echo a; echo b >&2; echo c; exit 3")
	expect(t, got, 3, Failed, "b\n")
	if stdout != "a\nc\n" || !slices.Equal(lines, []string{"b"}) {
		t.Errorf("stdout %q, lines %q", stdout, lines)
	}
	if got, stdout := List(t.Context(), Spec{Dir: "/nonexistent/x"}, "true"); got.Ended != NotStarted || stdout != "" {
		t.Errorf("%+v, %q", got, stdout)
	}
}

// TestAListingThatWritesTooMuchIsKilled: neither output alone passes 32 MiB.
func TestAListingThatWritesTooMuchIsKilled(t *testing.T) {
	t.Parallel()
	const half = "head -c 17000000 /dev/zero"
	got, stdout := List(t.Context(), Spec{}, half+"; "+half+" >&2; exec sleep 60")
	if got.Ended != KilledSize || got.Code != -9 || got.Finished.Sub(got.Started) > 50*time.Second {
		t.Errorf("%s, exit %d, after %v", got.Ended, got.Code, got.Finished.Sub(got.Started))
	}
	if len(stdout) != 17000000 {
		t.Errorf("%d bytes", len(stdout))
	}
	if got, _ := List(t.Context(), Spec{}, half); got.Ended != OK {
		t.Errorf("half of it: %s", got.Ended)
	}
}

func TestAListingThatEndsBeforeItsSizeIsSeenIsNoListing(t *testing.T) {
	t.Parallel()
	limit := real()
	for size, want := range map[int64]string{4: KilledSize, 5: OK} { // "four\n"
		limit.capture = size
		got, stdout := list(t.Context(), shell("echo four"), limit)
		if got.Ended != want || (stdout == "") == (want == OK) || (got.Code == 0) != (want == OK) {
			t.Errorf("limit %d: %s, exit %d, %q", size, got.Ended, got.Code, stdout)
		}
	}
}

func TestTheTimeLimitOfAListingIsTenMinutes(t *testing.T) {
	t.Parallel()
	expired, asked := make(chan func(), 1), time.Duration(0)
	limit := limits{maxListing, listingTime, func(wait time.Duration, end func()) *time.Timer {
		asked = wait
		expired <- end
		return time.NewTimer(time.Hour)
	}, kill}
	spec := shell("echo '5 tests listed'; echo started >&2; exec sleep 3600")
	spec.Line = func(string) *Event { (<-expired)(); return nil }
	got, _ := list(t.Context(), spec, limit)
	if got.Ended != KilledTime || got.Code == 0 || asked != 600*time.Second {
		t.Errorf("%+v, limit %v", got, asked)
	}
}

func TestWhatAListingLeavesRunningIsKilled(t *testing.T) {
	t.Parallel()
	got, stdout := List(t.Context(), Spec{}, "sleep 3600 & echo $!")
	left, err := strconv.Atoi(strings.TrimSpace(stdout))
	if got.Ended != OK || err != nil {
		t.Fatalf("%+v, %q", got, stdout)
	}
	eventually(t, "what it left is gone", func() bool { return gone(left) })
}

func TestAStopEndsAListing(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "child")
	cmd := helper(t, "lists", file)
	out, err := cmd.StderrPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	child := 0
	eventually(t, "the listing runs", func() bool {
		text, _ := os.ReadFile(file)
		child, _ = strconv.Atoi(strings.TrimSpace(string(text)))
		return child > 0
	})
	_ = cmd.Process.Signal(syscall.SIGTERM)
	for lines := bufio.NewScanner(out); lines.Scan(); {
		t.Log(lines.Text())
	}
	if code := exitOf(cmd.Wait()); code != 128+15 {
		t.Errorf("exit %d", code)
	}
	eventually(t, "the listing is gone", func() bool { return gone(child) })
}

// TestAListingHasTheEnvironmentOfItsCommand: another one could make the command build everything again.
func TestAListingHasTheEnvironmentOfItsCommand(t *testing.T) {
	t.Parallel()
	const show = `echo "$A $PYTHONPATH $PYTEST_ADDOPTS $CI_SCOPE_PYTEST_PROGRESS $CARGO_TERM_PROGRESS_WHEN"`
	spec := shell(show + " && : pytest")
	spec.Scripts, spec.Activity, spec.Extra = "/scripts", &syncBuffer{}, []string{"A=1"}
	want := Run(t.Context(), spec).Output
	if _, got := List(t.Context(), spec, show); got != want || !strings.Contains(got, "ci_scope_pytest_progress 1 ") {
		t.Errorf("%q, want %q", got, want)
	}
}
