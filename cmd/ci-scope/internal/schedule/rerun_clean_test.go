// Tests that the second run is an honest one: it begins with the commit alone, whatever the first run left behind.
package schedule

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

// Each script fails the first time, and without a clean it would pass the second time.
var leftBehind = map[string]string{
	// make keeps a stamp per package in the ignored build folder; package b has a test of the same name
	"stamps of make": `mkdir -p out; code=0
[ -f out/a.ok ] || { touch out/a.ok; echo '--- FAIL: TestSame (0.00s)'; code=1; }
echo '--- PASS: TestSame (0.00s)'; echo '--- PASS: TestMore (0.00s)'; exit $code`,
	// TestMain of package b ends without a name, once: it finds its database the next time
	"a failure without a name": `code=0
if [ $(wc -l < "$RUNS") -gt 1 ]; then echo '--- PASS: TestFlaky (0.00s)'; else echo '--- FAIL: TestFlaky (0.00s)'; code=1; fi
[ -f out/db ] || { mkdir -p out; touch out/db; echo 'no database'; printf 'FAIL\tb\t0.1s\n'; exit 1; }
echo '--- PASS: TestB (0.00s)'; exit $code`,
	// TestReads needs what TestWrites, which runs later, writes
	"the order of the tests": `code=0
if [ -f out/x ]; then echo '--- PASS: TestReads (0.00s)'; else echo '--- FAIL: TestReads (0.00s)'; code=1; fi
mkdir -p out; touch out/x; echo '--- PASS: TestWrites (0.00s)'; exit $code`,
	"a changed file": `echo '--- PASS: TestA (0.00s)'; grep -q new kept || { echo new > kept; echo '--- FAIL: TestKept (0.00s)'; exit 1; }`,
	"a commit of its own": `git log --format=%s | grep -q run && { echo '--- PASS: TestA (0.00s)'; exit 0; }
git -c user.name=t -c user.email=t@example.com commit -qm run --allow-empty; echo '--- FAIL: TestA (0.00s)'; exit 1`,
}

func TestWhatTheFirstRunLeftBehindDoesNotHelpTheSecond(t *testing.T) {
	for name, script := range leftBehind {
		r := flaky(t, "kept=old\n")
		r.Machine = loads(1, 107)
		got := r.Start(t.Context(), []Check{tested("go: echo run >> \"$RUNS\"\n" + script)})[0]
		if runs(t, r) != 2 || got.Status != result.Failed || !strings.Contains(got.Detail, "; failed twice; first failure: Test") {
			t.Errorf("%s: %d runs, %+v", name, runs(t, r), got)
		}
	}
}

// TestAnHonestFlakePasses: gradle would call a module that passed up to date and run no test of it, so fewer ran than
// before; after the clean all of them run. The step before, an install, runs again as well.
func TestAnHonestFlakePasses(t *testing.T) {
	r := flaky(t)
	r.Machine = loads(1, 107, 41)
	write(t, r, "out/old", "of an earlier build")
	module := `[ -d out/packages ] || { echo no packages; exit 3; }
ls out >> "$RUNS.seen"
[ -f out/a ] || { echo 'ATest > one() PASSED'; echo 'ATest > two() PASSED'; touch out/a; }
if [ $(wc -l < "$RUNS") -gt 1 ]; then echo 'BTest > slow() PASSED'; else echo 'BTest > slow() FAILED'; exit 1; fi`
	got := r.Start(t.Context(), []Check{tested("other: mkdir -p out/packages", "gradle: echo run >> \"$RUNS\"\n"+module)})[0]
	want := "3 tests passed; unstable under load: BTest > slow(); at load 107.0, memory normal; rerun passed at load 41.0, memory normal"
	if got.Status != result.Passed || got.Detail != want {
		t.Errorf("%+v", got)
	}
	seen, err := os.ReadFile(os.Getenv("RUNS") + ".seen")
	if err != nil || string(seen) != "old\npackages\npackages\n" {
		t.Errorf("the runs saw %q, %v", seen, err)
	}
}

func TestAnInstallThatFailsTheSecondTimeLeavesTheFirstResult(t *testing.T) {
	r := flaky(t)
	r.Machine = loads(1, 107)
	install := `[ ! -f "$RUNS" ] || { echo no network; exit 1; }`
	got := r.Start(t.Context(), []Check{tested("other: "+install, "go: "+secondTime+"echo '--- PASS: TestB (0s)'")})[0]
	if runs(t, r) != 1 || got.Status != result.Failed || !strings.Contains(got.Detail, "TestB") || !strings.HasSuffix(got.Detail, "; no rerun: project-tests:1, run again after the clean, failed") {
		t.Errorf("%d runs, %+v", runs(t, r), got)
	}
}

func TestNothingIsRemovedWithoutASecondRun(t *testing.T) {
	for name, row := range map[string]struct {
		log  *machine.Log
		file string // that is there before the run
		note string
	}{
		"nobody said disposable": {loads(1, 107), "out/mine", ""},
		"a quiet Mac":            {loads(1, 2), "out/mine", ""},
		"work in the checkout":   {loads(1, 107), "mine", "; no rerun: the checkout had changes before the run: mine"},
	} {
		r := flaky(t)
		r.Machine = row.log
		write(t, r, row.file, "x")
		if r.Clean = cleaner(t, r); name == "nobody said disposable" {
			r.Clean = nil
		}
		got := r.Start(t.Context(), []Check{tested("go: mkdir -p out; touch out/built new; " + secondTime)})[0]
		if runs(t, r) != 1 || got.Status != result.Failed || !strings.HasSuffix(got.Detail, row.note) || strings.Contains(got.Detail, "no rerun") != (row.note != "") {
			t.Errorf("%s: %d runs, %+v", name, runs(t, r), got)
		}
		for _, path := range []string{row.file, "out/built", "new"} {
			if _, err := os.Stat(filepath.Join(r.Input.Root, path)); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

func TestSeveralUnstableStepsFitIntoTheDetail(t *testing.T) {
	r := flaky(t)
	r.Machine = loads(1, 107)
	step := func(name string) string {
		return `go: echo run >> "$RUNS"; echo run >> "$RUNS.` + name + `"
[ $(wc -l < "$RUNS.` + name + `") -gt 1 ] && { echo '--- PASS: Test` + name + ` (0s)'; exit 0; }
echo '--- FAIL: Test` + name + ` (0s)'; echo '    a_test.go:4: ` + strings.Repeat("late ", 40) + `'; exit 1`
	}
	got := r.Start(t.Context(), []Check{tested(step("One"), step("Two"), step("Three"))})[0]
	if got.Status != result.Passed || len(got.Detail) > machine.DetailLimit || !strings.HasPrefix(got.Detail, "3 tests passed; 3 steps unstable under load: TestOne: late") ||
		!strings.HasSuffix(got.Detail, "rerun passed at load 107.0, memory normal") {
		t.Errorf("%d: %+v", len(got.Detail), got)
	}
}

const slow = "=== RUN   TestSlow\n    a_test.go:4: timed out after 2s waiting for the worker\n--- FAIL: TestSlow (2.00s)\n"

// long is a script that prints a failure with much before and after it.
func long(line string) string {
	other := strings.Repeat("=== RUN   TestOther\n    b_test.go:1: a log line that says nothing\n--- PASS: TestOther (0.00s)\n", 60)
	return "cat <<'END'\n" + other + line + other + "END\n"
}

func TestTheUnstableTestIsNamedFromTheMiddleOfALongOutput(t *testing.T) {
	r := flaky(t)
	r.Machine = loads(1, 107, 41)
	got := r.Start(t.Context(), []Check{tested("go: " + before(long(slow)+"exit 1", long("--- PASS: TestSlow (0.10s)\n")))})[0]
	want := "121 tests passed; unstable under load: TestSlow: timed out after 2s waiting for the worker; at load 107.0, memory normal; rerun passed at load 41.0, memory normal"
	if got.Status != result.Passed || got.Detail != want {
		t.Errorf("%+v", got)
	}
}

func TestTheNoteOfASecondRunSurvivesTheCutOfTheAgent(t *testing.T) {
	noise := "echo '" + strings.Repeat("разбор журнала без точки ", 60) + "'; echo 'b_test.go:7: second broke'; "
	for name, row := range map[string]struct{ second, note string }{
		"not accepted": {passA, "; rerun not accepted: it ran 1 test, the first run 121"},
		"failed twice": {noise + "exit 1", "; failed twice; first failure: TestSlow: timed out after 2s waiting for the worker"},
	} {
		r := flaky(t)
		r.Machine = loads(1, 107)
		got := r.Start(t.Context(), []Check{tested("go: " + before(long(slow)+noise+"exit 1", row.second))})[0]
		if got.Status != result.Failed || len(got.Detail) > machine.DetailLimit || !strings.HasSuffix(got.Detail, row.note) || !strings.Contains(got.Detail, "broke") {
			t.Errorf("%s: %d bytes, %+v", name, len(got.Detail), got)
		}
	}
}

func TestARefusedSecondRunDoesNotChangeTheRememberedTotal(t *testing.T) {
	for name, row := range map[string]struct {
		second string
		want   int
	}{
		"refused":  {passA, 3},
		"accepted": {strings.Join([]string{passA, passA, passA, passA}, "; "), 4},
	} {
		r := flaky(t)
		r.Machine = loads(1, 107)
		script := before(strings.Join([]string{passA, passA, failB}, "; ")+"; exit 1", row.second)
		r.Start(t.Context(), []Check{tested("go: " + script)})
		if known := r.Totals.Count(teststep.StepKey("O/r", "tests", "step 1")); known == nil || *known != row.want {
			t.Errorf("%s: %v, want %d", name, known, row.want)
		}
	}
}

// TestWhatOtherChecksInstalledIsInstalledAgain: web-quality installs the packages that the tests use, and a check before it
// builds. Their verdicts stay, their second output is kept, and all of it has an empty temporary folder.
func TestWhatOtherChecksInstalledIsInstalledAgain(t *testing.T) {
	r := flaky(t)
	r.Machine, r.Timings = loads(1, 107), timings.New(time.Now)
	var ended []string
	var mu sync.Mutex
	r.Ended = func(check string, one command.Outcome) {
		mu.Lock()
		defer mu.Unlock()
		ended = append(ended, fmt.Sprintf("%s again %d: %s", check, one.Again, strings.TrimSpace(one.Output)))
	}
	build := check("rust-quality", sh("mkdir -p out && touch out/built; echo built"))
	install := check("web-quality", sh("[ -f out/built ] && mkdir out/packages; echo installed"), sh("ls out; ls -A \"$TMPDIR\" | grep stamp; touch \"$TMPDIR/stamp\""))
	install.After = []string{"rust-quality"}
	tests := tested("go: ls out/packages && [ ! -f \"$TMPDIR/stamp2\" ] || exit 3; touch \"$TMPDIR/stamp2\"; " + secondTime + "echo '--- PASS: TestB (0s)'")
	tests.After = []string{"rust-quality", "web-quality"}
	t.Setenv("TMPDIR", t.TempDir())
	got := r.Start(t.Context(), []Check{build, install, tests})
	for _, one := range got {
		if one.Status != result.Passed {
			t.Errorf("%+v", one)
		}
	}
	want := []string{
		"rust-quality again 0: built", "web-quality again 0: installed", "web-quality again 0: built\npackages", "project-tests again 0: --- PASS: TestA (0s)\n--- FAIL: TestB (0s)\nfirst broke",
		"rust-quality again 1: built", "web-quality again 1: installed", "web-quality again 2: built\npackages", "project-tests again 1: --- PASS: TestA (0s)\n--- PASS: TestB (0s)",
	}
	if !slices.Equal(ended, want) {
		t.Errorf("%q", ended)
	}
	if left, err := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "ci-*")); err != nil || len(left) > 0 {
		t.Errorf("left %q, %v", left, err)
	}
	count := 0
	for _, entry := range r.Timings.Finish() {
		if entry.Name == "web-quality:1" {
			count++
		}
	}
	if count != 2 {
		t.Errorf("%d timings of web-quality:1", count)
	}
}

func TestWhyAPreparationEndsTheSecondRun(t *testing.T) {
	for name, row := range map[string]struct {
		install string // the second time
		want    string
	}{
		"fails":     {"exit 4", "failed"},
		"cancelled": {"echo '::ci-scope-progress:: {\"step\":\"second\"}'; sleep 600", "was cancelled"},
	} {
		r := flaky(t)
		r.Machine = loads(1, 107)
		ctx, cancel := context.WithCancel(t.Context())
		if name == "cancelled" {
			r.Activity = stopAt{"second", cancel}
		}
		install := check("web-quality", sh("[ ! -f \"$RUNS\" ] || { "+row.install+"; }"))
		tests := tested("go: " + secondTime)
		tests.After = []string{"web-quality"}
		got := r.Start(ctx, []Check{install, tests})
		cancel()
		if got[0].Status != result.Passed || got[1].Status != result.Failed || !strings.HasSuffix(got[1].Detail, "; no rerun: web-quality:1, run again after the clean, "+row.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
