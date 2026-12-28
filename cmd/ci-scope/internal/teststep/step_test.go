// Tests how the count of one step is worded for the agent (ported from Python), and gradle's reports.
package teststep

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

// stepping begins a step called core beside one of 20 tests, after done tests.
func stepping(runner string, total *int, listed bool, done int) *StepCounter {
	plan := &Plan{lane: testsLane, done: done, steps: []step{
		{name: "core", runner: runner, total: total, listed: listed}, {name: "web", runner: vitest, total: new(20), listed: true},
	}}
	counter, _ := plan.Begin(0, "/nonexistent")
	return counter
}

func text(event *command.Event) string {
	if event == nil {
		return "none"
	}
	shown := event.Step
	for _, number := range []*int{event.Current, event.Total} {
		if number == nil {
			shown += " -"
		} else {
			shown += fmt.Sprintf(" %d", *number)
		}
	}
	if event.Approx {
		shown += " approx"
	}
	return shown + " " + event.Detail
}

func TestTheEventsOfAStep(t *testing.T) {
	t.Parallel()
	marker := func(fields string) string { return "::ci-scope-progress:: {" + fields + "}" }
	for name, row := range map[string]struct {
		counter *StepCounter
		lines   []string
		want    []string // the last events
		counted tally
	}{
		"on top of earlier steps": {stepping("cargo", new(100), true, 10), []string{"     Running unittests src/lib.rs (x)", "test a ... ok"},
			[]string{"none", "tests 11 120 core · cargo · lib.rs"}, tally{1, 0}},
		"a remembered part": {stepping("cargo", new(1), false, 0), []string{"test a ... ok"}, []string{"tests 1 21 approx core · cargo"}, tally{1, 0}},
		"a remembered 0":    {stepping("cargo", new(0), false, 0), []string{"test a ... ok"}, []string{"tests 1 20 core · cargo"}, tally{1, 0}},
		"an unknown part":   {stepping("cargo", nil, false, 0), []string{"test a ... ok"}, []string{"tests 1 - core · cargo"}, tally{1, 0}},
		"more than the total": {stepping("cargo", new(1), true, 20), []string{"test a ... ok", "test b ... ok"},
			[]string{"tests 21 21 core · cargo", "tests 22 - core · cargo"}, tally{2, 0}},
		"the compile bar": {stepping("cargo", new(100), true, 0), []string{"    Building [=====>   ] 220/222: serde, tokio"},
			[]string{"build 220 222 core · serde, tokio"}, tally{}},
		"a runner of its own": {stepping("other", nil, false, 0), []string{"--- PASS: TestX (0.00s)"}, []string{"tests 1 - core · go test"}, tally{1, 0}},
		"pytest's plugin": {stepping("pytest", new(100), true, 4), []string{marker(`"step":"pytest","current":3,"total":7`), "3 passed in 0.1s"},
			[]string{"tests 7 120 core · pytest", "none"}, tally{3, 0}},
		"pytest twice": {stepping("pytest", nil, false, 0), []string{marker(`"step":"pytest","current":3`), "3 passed in 0.1s", marker(`"step":"pytest","current":0`), marker(`"step":"pytest","current":2`)},
			[]string{"tests 3 - core · pytest", "none", "tests 3 - core · pytest", "tests 5 - core · pytest"}, tally{3, 0}},
		"another marker": {stepping("pytest", nil, false, 0), []string{marker(`"step":"lint","current":1,"total":2`)}, []string{"core 1 2 lint"}, tally{}},
		"counts of a marker": {stepping("pytest", nil, false, 0),
			[]string{marker(`"step":"pytest","current":1000000000`), marker(`"step":"pytest","current":1000000001`), marker(`"step":"pytest","current":true`)},
			[]string{"tests 1000000000 - core · pytest", "core - - pytest", "core - - pytest"}, tally{}},
		"vitest's files and summary": {stepping("vitest", new(100), true, 0),
			[]string{" ✓ a.test.js (3 tests | 1 skipped) 1ms", " ❯ b.test.js (1 test | 1 failed) 2ms", "      Tests  1 failed | 2 passed | 1 skipped (4)"},
			[]string{"tests 2 120 core · vitest", "tests 3 120 core · vitest", "tests 3 120 core · vitest"}, tally{4, 1}},
		"vitest's files elsewhere": {stepping("other", nil, false, 0), []string{" ✓ a.test.js (3 tests) 1ms"}, []string{"none"}, tally{}},
		"unittest without -v": {stepping("unittest", nil, false, 0), []string{"......", "Ran 6 tests in 0.1s", "", "OK (skipped=2)"},
			[]string{"none", "tests 6 - core · unittest", "none", "none"}, tally{6, 2}},
		"unittest with -v": {stepping("unittest", nil, false, 0), []string{"test_a (m.T) ... ok", "test_b (m.T) ... ok", "Ran 2 tests in 0.1s", "OK"},
			[]string{"tests 1 - core · unittest", "tests 2 - core · unittest", "none", "none"}, tally{2, 0}},
		"gradle's lines": {stepping("gradle", nil, false, 0), []string{"> Task :app:test FAILED", "a.FooTest > bar() PASSED", "a.FooTest > baz() SKIPPED"},
			[]string{"none", "tests 1 - core · gradle", "tests 2 - core · gradle"}, tally{2, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			for at, line := range row.lines {
				if got := text(row.counter.Line(line)); got != row.want[at] {
					t.Errorf("%q: %s, want %s", line, got, row.want[at])
				}
			}
			if row.counter.tally != row.counted {
				t.Errorf("counted %v, want %v", row.counter.tally, row.counted)
			}
		})
	}
}

func TestOnlyPytestAloneInItsStepTellsTheTotal(t *testing.T) {
	t.Parallel()
	for whole, want := range map[bool]string{true: "tests 3 27 core · pytest", false: "tests 3 120 core · pytest"} {
		counter := stepping("pytest", new(100), true, 0)
		counter.plan.steps[0].whole = whole
		if got := text(counter.Line(`::ci-scope-progress::{"step":"pytest","current":3,"total":7}`)); got != want {
			t.Errorf("alone %v: %s, want %s", whole, got, want)
		}
	}
}

func TestALaterStepStartsOnTheCountSoFar(t *testing.T) {
	t.Parallel()
	for name, row := range map[string]struct {
		plan *Plan
		want string
	}{
		"nothing known":        {&Plan{lane: testsLane, steps: []step{{name: "s", runner: "other"}}}, "tests - - s"},
		"a total":              {&Plan{lane: testsLane, steps: []step{{name: "s", runner: "go", total: new(5)}}}, "tests - 5 approx s · go"},
		"after others":         {&Plan{lane: testsLane, done: 7, steps: []step{{name: "s", runner: "go", total: new(9)}}}, "tests - - s · go · 7/≈9 so far"},
		"after others, no sum": {&Plan{lane: testsLane, done: 7, steps: []step{{name: "s", runner: "go"}}}, "tests - - s · go · 7 so far"},
		"no lane of tests":     {&Plan{lane: "rust-quality", done: 7, steps: []step{{name: "s"}}}, "none"},
	} {
		if _, event := row.plan.Begin(0, ""); text(event) != row.want {
			t.Errorf("%s: %s, want %s", name, text(event), row.want)
		}
	}
}

// report writes a file of gradle's under root.
func report(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGradlesReports(t *testing.T) {
	t.Parallel()
	recorded, err := os.ReadFile("testdata/TEST-a.FooTest.xml")
	if err != nil {
		t.Fatal(err)
	}
	root, started := t.TempDir(), time.Now().Add(-time.Second)
	folder := root + "/app/build/test-results/testDebugUnitTest/"
	report(t, folder+"TEST-a.FooTest.xml", string(recorded))
	b := report(t, folder+"TEST-b.BarTest.xml", `<testsuites tests="50"><testsuite name="b" tests="2" skipped="0">`)
	report(t, root+"/build/test-results/test/TEST-root.xml", `<testsuite tests="10">`)
	report(t, root+"/a/b/.c/build/test-results/test/TEST-deep.xml", `<testsuite tests="100" skipped="100">`)
	for _, nothing := range []string{
		root + "/a/b/c/d/build/test-results/test/TEST-too-deep.xml", root + "/build/test-results/TEST-too-high.xml",
		folder + "other.xml", folder + "TEST-x.txt", folder + "sub/TEST-x.xml",
	} {
		report(t, nothing, `<testsuite tests="1000">`)
	}
	report(t, folder+"TEST-late.xml", fmt.Sprintf("%4096s", "")+`<testsuite tests="1000">`)
	report(t, folder+"TEST-none.xml", `<testsuite name="x">`)
	old := report(t, folder+"TEST-c.OldTest.xml", `<testsuite tests="1000">`)
	if err := os.Chtimes(old, started.Add(-time.Hour), started.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b, folder+"TEST-d.Link.xml"); err != nil {
		t.Fatal(err)
	}
	if got := gradleReports(root, started); got != (tally{115, 101}) {
		t.Errorf("%v", got)
	}
	if err := os.Symlink(root+"/app", root+"/linked"); err != nil { // Python's glob follows a folder's link too
		t.Fatal(err)
	}
	if got := gradleReports(root, started); got != (tally{120, 102}) {
		t.Errorf("with a linked folder %v", got)
	}
}

func TestGradlesReportsAreLookedAtEveryFiveSeconds(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	add := func(name string, tests int) { // the fake clock is years behind the times of these files
		report(t, root+"/build/test-results/test/TEST-"+name+".xml", fmt.Sprintf(`<testsuite tests="%d" skipped="1">`, tests))
	}
	add("a", 3)
	synctest.Test(t, func(t *testing.T) {
		counter := stepping("gradle", nil, false, 0)
		counter.root = root
		look := func(what string, last bool, want string) {
			if got := text(counter.Tick(last)); got != want {
				t.Errorf("%s: %s, want %s", what, got, want)
			}
		}
		look("the first look", false, "tests 3 - core · gradle")
		add("b", 2)
		time.Sleep(gradleEvery - time.Nanosecond)
		look("too soon", false, "none")
		time.Sleep(time.Nanosecond)
		look("after 5 s", false, "tests 5 - core · gradle")
		time.Sleep(gradleEvery)
		look("nothing new", false, "none")
		add("c", 4)
		look("at the end", true, "tests 9 - core · gradle")
		if got := text(counter.Line("a.FooTest > bar PASSED")); got != "none" || counter.tally != (tally{9, 3}) {
			t.Errorf("a line after more reports: %s, %v", got, counter.tally)
		}
		if other := stepping("go", nil, false, 0); text(other.Tick(true)) != "none" {
			t.Error("a step of go looks for reports")
		}
	})
}
