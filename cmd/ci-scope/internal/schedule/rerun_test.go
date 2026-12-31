// Tests which failed steps run a second time, and what the result says then. The readings are given: no test judges by
// the load of this Mac.
package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// loads gives a reading for each load, on 10 cores, and then the last one again. The first is that of the start.
func loads(values ...float64) *machine.Log {
	var mu sync.Mutex
	first := make(chan struct{})
	begun := sync.OnceFunc(func() { close(first) })
	log := machine.NewLog(context.Background(), func(context.Context) machine.Reading {
		mu.Lock()
		defer mu.Unlock()
		defer begun()
		value := values[0]
		if len(values) > 1 {
			values = values[1:]
		}
		return machine.Reading{Load: &machine.Load{value}, Cores: 10, Memory: machine.Normal, Display: machine.On, Screen: machine.Unlocked}
	})
	<-first // the start is read beside the run
	return log
}

// flaky is a runner in a clean checkout with these files, "path=text", where a step may run twice. What is under out/ is
// ignored. $RUNS is a file beside the checkout, and none of the user's git settings count.
func flaky(t *testing.T, files ...string) Runner {
	t.Helper()
	r := counting(t)
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1", "XDG_CONFIG_HOME": "/dev/null", "HOME": t.TempDir(), "RUNS": filepath.Join(t.TempDir(), "runs"),
	} {
		t.Setenv(name, value)
	}
	for _, file := range append(files, ".gitignore=out/\n") {
		path, text, _ := strings.Cut(file, "=")
		write(t, r, path, text)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "x"}} {
		if _, err := gitfiles.Git(t.Context(), r.Input.Root, args...); err != nil {
			t.Fatal(err)
		}
	}
	r.Clean = cleaner(t, r)
	return r
}

// cleaner is asked before the run.
func cleaner(t *testing.T, r Runner) func(context.Context) error {
	t.Helper()
	disposable, err := gitfiles.NewDisposable(t.Context(), r.Input.Root, r.Input.Root, "")
	if err != nil {
		return func(context.Context) error { return err }
	}
	return disposable.Clean
}

func write(t *testing.T, r Runner, path, text string) {
	t.Helper()
	path = filepath.Join(r.Input.Root, path)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// secondTime is a script that fails the first time and then does the rest. Each run is one line of $RUNS.
const secondTime = `echo run >> "$RUNS"; echo '--- PASS: TestA (0s)'; [ $(wc -l < "$RUNS") -gt 1 ] || { echo '--- FAIL: TestB (0s)'; echo first broke; exit 1; }; `

func runs(t *testing.T, _ Runner) int {
	t.Helper()
	text, err := os.ReadFile(os.Getenv("RUNS"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(text), "\n")
}

func TestATestStepThatPassesTheSecondTimeUnderLoadPasses(t *testing.T) {
	r := flaky(t)
	r.Machine = loads(1, 107, 41)
	var ended []command.Outcome
	r.Ended = func(_ string, one command.Outcome) { ended = append(ended, one) }
	got := r.Start(t.Context(), []Check{tested("go: "+secondTime+"echo '--- PASS: TestB (0s)'", "go: echo '--- PASS: TestC (0s)'")})[0]
	want := "3 tests passed; unstable under load: TestB; at load 107.0, memory normal; rerun passed at load 41.0, memory normal"
	if got.Status != result.Passed || got.Detail != want {
		t.Errorf("%s %q", got.Status, got.Detail)
	}
	report := r.Machine.Report(context.Background())
	if len(report.Failures) != 1 || report.Failures[0].Rerun == nil || !strings.Contains(report.Failures[0].Rerun.FirstFailure, "TestB") {
		t.Errorf("report %+v", report.Failures)
	}
	if runs(t, r) != 2 || len(ended) != 3 || ended[0].Again != 0 || ended[1].Again != 1 || ended[2].Again != 0 || !strings.Contains(ended[0].Output, "first broke") {
		t.Errorf("%d runs, ended %+v", runs(t, r), ended)
	}
}

func TestATestStepThatFailsTwiceUnderLoadFails(t *testing.T) {
	r := flaky(t)
	r.Machine = loads(1, 107, 41)
	got := r.Start(t.Context(), []Check{tested("go: " + secondTime + "echo 'second broke'; exit 3")})[0]
	if got.Status != result.Failed || !strings.Contains(got.Detail, "second broke") || strings.Contains(got.Detail, "unstable") {
		t.Errorf("%+v", got)
	}
	failures := r.Machine.Report(context.Background()).Failures
	if runs(t, r) != 2 || len(failures) != 1 || failures[0].Rerun == nil || failures[0].Rerun.Status != machine.Failed || !strings.Contains(failures[0].Rerun.FirstFailure, "TestB") {
		t.Errorf("%d runs, failures %+v", runs(t, r), failures)
	}
}

func TestOnlyAFailedTestStepOfAnOverloadedMacRunsAgain(t *testing.T) {
	short, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	for name, row := range map[string]struct {
		log   *machine.Log
		check Check
		ctx   context.Context
		runs  int
	}{
		"overloaded":                 {loads(1, 20), tested("go: " + secondTime + "echo '--- PASS: TestB (0s)'"), t.Context(), 2},
		"a limit far away":           {loads(1, 20), tested("go: " + secondTime + "echo '--- PASS: TestB (0s)'"), short, 2},
		"a crash":                    {loads(1, 20), tested("go: echo run >> \"$RUNS\"; " + failB + "; kill -SEGV $$"), t.Context(), 2},
		"other, but it showed tests": {loads(1, 20), tested("other: " + secondTime + "echo '--- PASS: TestB (0s)'"), t.Context(), 2},
		"quiet":                      {loads(107, 19.9), tested("go: " + secondTime + "echo '--- PASS: TestB (0s)'"), t.Context(), 1},
		"switched off":               {loads(1, 107), tested("go: " + secondTime + "echo '--- PASS: TestB (0s)'"), t.Context(), 1},
		"no readings":                {nil, tested("go: " + secondTime + "echo '--- PASS: TestB (0s)'"), t.Context(), 1},
		"an install or a build":      {loads(1, 107), tested("other: echo run >> \"$RUNS\"; echo no space; exit 1"), t.Context(), 1},
		"not found":                  {loads(1, 107), tested("go: echo run >> \"$RUNS\"; " + failB + "; exit 127"), t.Context(), 1},
		"no test result":             {loads(1, 107), tested("go: echo run >> \"$RUNS\"; echo does not compile; exit 1"), t.Context(), 1},
		"no failed test by name":     {loads(1, 107), tested("other: echo run >> \"$RUNS\"; echo '--- PASS: fake (0s)'; echo 'a.go:3:1: undefined: x'; exit 1"), t.Context(), 1},
		"a language check":           {loads(1, 107), check("go-quality", sh(secondTime)), t.Context(), 1},
		"a policy gate":              {loads(1, 107), check("code-linter", sh(secondTime)), t.Context(), 1},
	} {
		r := flaky(t)
		r.Machine = row.log
		if name == "switched off" {
			r.Clean = nil
		}
		got := r.Start(row.ctx, []Check{row.check})[0]
		if found := runs(t, r); found != row.runs || (got.Status == result.Passed) != (row.runs == 2 && name != "a crash") {
			t.Errorf("%s: %d runs, %+v", name, found, got)
		}
		if row.log != nil && len(row.log.Report(context.Background()).Failures) != 1 {
			t.Errorf("%s: readings %+v", name, row.log.Report(context.Background()).Failures)
		}
		if strings.HasPrefix(name, "no") && row.log != nil && row.log.Report(t.Context()).Failures[0].Tests {
			t.Errorf("%s counts as a failed test: the whole check may then run again", name)
		}
	}
}

func TestASecondRunThatIsStoppedLeavesTheFirstResult(t *testing.T) {
	r := flaky(t)
	r.Machine = loads(1, 107)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.Activity = stopAt{"second", cancel}
	script := secondTime + `echo '::ci-scope-progress:: {"step":"second"}'; sleep 600`
	got := r.Start(ctx, []Check{tested("go: " + script)})[0]
	failures := r.Machine.Report(context.Background()).Failures
	if got.Status != result.Failed || !strings.Contains(got.Detail, "TestB") || len(failures) != 1 || failures[0].Rerun == nil || failures[0].Rerun.Status != machine.Stopped {
		t.Errorf("%+v, failures %+v", got, failures)
	}
}

// stopAt stops the run when an event has this text.
type stopAt struct {
	text string
	stop func()
}

func (s stopAt) Write(line []byte) (int, error) {
	if strings.Contains(string(line), s.text) {
		s.stop()
	}
	return len(line), nil
}

func TestAGateThatFailsHasAReadingToo(t *testing.T) {
	t.Parallel()
	r := runner(t)
	r.Machine = loads(1, 107)
	r.Gates = gate.Registry{fakeGate{"file-roles", func(context.Context, gate.Input) result.Result {
		return result.Result{ID: "file-roles", Status: result.Failed, Detail: "no header"}
	}}}
	r.Start(t.Context(), []Check{check("file-roles")})
	failures := r.Machine.Report(context.Background()).Failures
	if len(failures) != 1 || failures[0].Check != "file-roles" || failures[0].Step != 0 || failures[0].Tests || !failures[0].Reading.Overloaded() {
		t.Errorf("%+v", failures)
	}
}

// before is a script that does one thing the first time and another the second. Each run is one line of $RUNS.
func before(first, second string) string {
	return "echo run >> \"$RUNS\"; if [ $(wc -l < \"$RUNS\") -gt 1 ]; then " + second + "\nelse " + first + "\nfi"
}

const (
	passA = "echo '--- PASS: TestA (0s)'"
	passC = "echo '--- PASS: TestC (0s)'"
	failB = "echo '--- FAIL: TestReal (0s)'"

	passReal = "echo '--- PASS: TestReal (0s)'"
)

func TestASecondRunWithFewerTestsIsNoPass(t *testing.T) {
	for name, row := range map[string]struct {
		script string
		note   string // "" : it passes
	}{
		"no test at all":             {"go: " + before(failB+"; exit 1", "exit 0"), "its output shows no test that ran (go test needs -v)"},
		"the failed one is left out": {"go: " + before(passA+"; "+failB+"; exit 1", passA), "it ran 1 test, the first run 2"},
		"one is skipped":             {"go: " + before(failB+"; exit 1", passA+"; echo '    --- SKIP: TestReal/a (0s)'"), "it skipped 1 test, the first run 0"},
		"a pytest test is skipped":   {"pytest: " + before("echo 'FAILED a.py::test_a - late'; echo '1 failed in 0.1s'; exit 1", "echo '2 passed, 1 skipped in 0.1s'"), "it skipped 1 test, the first run 0"},
		"a failure, but exit 0":      {"go: " + before(failB+"; exit 1", passA+"; echo '    --- FAIL: TestReal/a (0s)'"), "its output tells a failure: TestReal/a"},
		"an unnamed one, but exit 0": {"pytest: " + before("echo 'FAILED a.py::test_a - late'; echo '1 failed in 0.1s'; exit 1", "echo '1 passed, 1 error in 0.1s'"), "its output tells a failure: 1 passed, 1 error in 0.1s"},
		"as many":                    {"go: " + before(passA+"; "+failB+"; exit 1", passA+"; "+passReal), ""},
		"more":                       {"go: " + before(failB+"; exit 1", passA+"; "+passReal), ""},
	} {
		r := flaky(t)
		r.Machine = loads(1, 107)
		got := r.Start(t.Context(), []Check{tested(row.script)})[0]
		if found := runs(t, r); found != 2 {
			t.Errorf("%s: %d runs", name, found)
		}
		if row.note == "" {
			if got.Status != result.Passed {
				t.Errorf("%s: %+v", name, got)
			}
			continue
		}
		at := strings.Index(got.Detail, "; rerun not accepted: "+row.note)
		if got.Status != result.Failed || at < 0 {
			t.Errorf("%s: %+v", name, got)
		}
		failures := r.Machine.Report(t.Context()).Failures
		if len(failures) != 1 || failures[0].Rerun == nil || failures[0].Rerun.Status != machine.NotAccepted {
			t.Errorf("%s: %+v", name, failures)
		}
	}
}

func TestBothFailuresAreInTheDetail(t *testing.T) {
	for second, want := range map[string][]string{
		"echo 'b_test.go:9: second broke'; exit 1": {"second broke", "failed twice; first failure: ", "TestReal"},
		"exit 1": {"TestReal", "failed twice, the second time without output"},
	} {
		r := flaky(t)
		r.Machine = loads(1, 107)
		got := r.Start(t.Context(), []Check{tested("go: " + before(failB+"; exit 1", second))})[0]
		rest := got.Detail
		for _, text := range want { // in this order
			_, after, found := strings.Cut(rest, text)
			if !found || got.Status != result.Failed {
				t.Errorf("%q: %+v", second, got)
			}
			rest = after
		}
	}
}
