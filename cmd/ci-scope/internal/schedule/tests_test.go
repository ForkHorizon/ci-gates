// Tests that the tests a check ran reach its result, its events and the counts for the next run.
package schedule

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
)

// tested is the check of a tests lane with these steps, "runner: script".
func tested(steps ...string) Check {
	one := check("project-tests")
	for at, text := range steps {
		runner, script, _ := strings.Cut(text, ": ")
		one.Spec.Steps = append(one.Spec.Steps, checkspec.Step{Name: fmt.Sprint("step ", at+1), Runner: runner, Command: script})
		one.Commands = append(one.Commands, sh(script))
	}
	return one
}

func counting(t *testing.T) Runner {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	r := runner(t)
	r.Totals, r.Repository = &teststep.Totals{}, "O/r"
	return r
}

func TestTheDetailOfAPassedCheckHasItsTests(t *testing.T) {
	r := counting(t)
	skips := "echo 'test_a (m.T) ... ok'; echo \"test_b (m.T) ... skipped 'why'\""
	other := check("rust-quality", sh("echo 'test a ... ok'; echo 'test b ... ignored'"), sh("echo 'test d ... ok'"), sh("echo 'test e ... ignored'"))
	for name, row := range map[string]struct {
		check Check
		want  string
	}{
		"passed and skipped":        {tested("other: " + skips), "1 tests passed, 1 skipped"},
		"every step":                {tested("other: "+skips, "go: echo '--- PASS: TestA (0s)'"), "2 tests passed, 1 skipped"},
		"a step with skips alone":   {tested("unittest: echo 'Ran 0 tests in 0.000s'; echo 'OK (skipped=1)'", "go: echo '--- PASS: TestA (0s)'; echo '--- PASS: TestB (0s)'"), "1 tests passed, 1 skipped"},
		"skipped only":              {tested("other: echo 'test a ... ignored'"), "0 tests passed, 1 skipped"},
		"a vitest summary":          {tested("vitest: echo '      Tests  2 passed | 1 skipped (3)'"), "2 tests passed, 1 skipped"},
		"none recognised":           {tested("pytest: echo '..  [100%]'"), result.CountUnknown},
		"a check of another kind":   {other, "2 tests passed, 2 skipped"},
		"another kind without them": {check("rust-quality", sh("echo all good")), ""},
	} {
		for _, again := range []string{"", ", again"} { // a remembered total is not what is expected
			if got := r.Start(t.Context(), []Check{row.check})[0]; got.Status != result.Passed || got.Detail != row.want {
				t.Errorf("%s%s: %+v, want %q", name, again, got, row.want)
			}
		}
	}
	failed := r.Start(t.Context(), []Check{tested("other: echo 'test a ... ok'; echo boom; exit 1")})[0]
	if failed.Status != result.Failed || strings.Contains(failed.Detail, "passed") || !strings.Contains(failed.Detail, "boom") {
		t.Errorf("a failed one: %+v", failed)
	}
}

func TestGradlesReportsCountAtTheEnd(t *testing.T) {
	r := counting(t)
	script := `gradle: mkdir -p build/test-results/test; echo '<testsuite tests="4" skipped="1">' > build/test-results/test/TEST-a.xml`
	if got := r.Start(t.Context(), []Check{tested(script)})[0]; got.Detail != "3 tests passed, 1 skipped" {
		t.Errorf("%+v", got)
	}
}

// seen makes a file once an event with this text is sent.
type seen struct{ text, file string }

func (s seen) Write(line []byte) (int, error) {
	if !strings.Contains(string(line), s.text) {
		return len(line), nil
	}
	return len(line), os.WriteFile(s.file, nil, 0o600)
}

// TestGradlesReportsCountWhileItRuns: the step ends well only after the count of its report was sent.
func TestGradlesReportsCountWhileItRuns(t *testing.T) {
	r := counting(t)
	report := filepath.Join(r.Input.Root, "build/test-results/test/TEST-a.xml")
	if err := os.MkdirAll(filepath.Dir(report), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(report, []byte(`<testsuite tests="4" skipped="1">`), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour) // as if the step wrote it: the first look finds it
	if err := os.Chtimes(report, later, later); err != nil {
		t.Fatal(err)
	}
	told := filepath.Join(t.TempDir(), "told")
	r.Activity = seen{`"current":4`, told}
	script := fmt.Sprintf(`gradle: n=0; until [ -e '%s' ]; do n=$((n+1)); [ $n -gt 200 ] && exit 9; sleep 0.05; done`, told)
	if got := r.Start(t.Context(), []Check{tested(script)})[0]; got.Status != result.Passed {
		t.Errorf("%+v", got)
	}
}

func TestTheEventsOfATestsLane(t *testing.T) {
	r, sent := counting(t), &events{}
	r.Activity = sent
	r.Totals.Remember(teststep.StepKey("o/r", "tests", "step 1"), 1)
	r.Totals.Remember(teststep.StepKey("o/r", "tests", "step 2"), 8)
	r.Start(t.Context(), []Check{tested("other: echo 'test a ... ok'; echo 'test b ... ok'", "go: echo '--- PASS: TestA (0s)'")})
	running := func(more map[string]any) map[string]any {
		more["state"] = "running"
		return more
	}
	want := []map[string]any{
		running(map[string]any{"step": "echo 'test 1/2"}),
		running(map[string]any{"step": "tests", "total": 9.0, "approx": true, "detail": "step 1"}),
		running(map[string]any{"step": "tests", "current": 2.0, "total": 9.0, "approx": true, "detail": "step 1 · cargo test"}),
		running(map[string]any{"step": "echo '--- 2/2"}),
		running(map[string]any{"step": "counting tests", "detail": "step 2"}),
		running(map[string]any{"step": "tests", "detail": "step 2 · go · 2/≈10 so far"}),
		running(map[string]any{"step": "tests", "current": 3.0, "total": 10.0, "approx": true, "detail": "step 2 · go"}),
		{"state": "passed"},
	}
	for _, event := range want {
		if step, _ := event["step"].(string); strings.HasPrefix(step, "echo") {
			event["step"] = "echo" + step[strings.LastIndex(step, " "):]
		}
	}
	sent.lines = slices.DeleteFunc(sent.lines, func(line string) bool {
		return strings.Contains(line, `"current":1,`) // right too: a look that came between the two lines of step 1
	})
	if got := sent.of(t, "project-tests"); !reflect.DeepEqual(got, want) {
		t.Errorf("%v\nwant %v", got, want)
	}
	for name, want := range map[string]int{"step 1": 2, "step 2": 1} {
		if got := r.Totals.Count(teststep.StepKey("o/r", "tests", name)); got == nil || *got != want {
			t.Errorf("%s: remembered %v, want %d", name, got, want)
		}
	}
}

func TestEveryEndedCommandIsHandedOver(t *testing.T) {
	r := counting(t)
	var got []string
	r.Ended = func(id string, ended command.Outcome) {
		got = append(got, fmt.Sprintf("%s %d %s", id, ended.Code, strings.TrimSpace(ended.Output)))
	}
	r.Start(t.Context(), []Check{check("x", sh("echo one"), sh("echo two; exit 3"), sh("echo three"))})
	if want := []string{"x 0 one", "x 3 two"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestWithoutTotalsNoFileIsMade(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	runner(t).Start(t.Context(), []Check{tested("other: echo 'test a ... ok'")})
	if files, err := os.ReadDir(cache); err != nil || len(files) != 0 {
		t.Errorf("%v, error %v", files, err)
	}
}

func TestACheckExpectsWhatItsCommandsListed(t *testing.T) {
	t.Parallel()
	var tests result.TestCount
	for _, row := range []struct {
		done, skipped, expected int
		want                    result.TestCount
	}{
		{5, 1, 7, result.TestCount{Done: 5, Expected: 7, Skipped: 1}},
		{5, 0, 0, result.TestCount{Done: 10, Expected: 12, Skipped: 1}},
		{0, 2, 9, result.TestCount{Done: 10, Expected: 12, Skipped: 3}}, // a command that counted nothing promises nothing
	} {
		if add(&tests, row.done, row.skipped, row.expected); tests != row.want {
			t.Errorf("%+v, want %+v", tests, row.want)
		}
	}
}
