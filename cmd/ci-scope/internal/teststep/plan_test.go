// Tests what a check's plan counts, remembers and keeps to itself.
package teststep

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
)

func shell(script string) checkspec.Command {
	return checkspec.Command{Argv: []string{"/bin/sh", "-c", script}}
}

func TestStepsAreNamedAsInPython(t *testing.T) {
	t.Parallel()
	typed := checkspec.Spec{ID: "project-tests", Steps: []checkspec.Step{{Name: "core", Runner: "cargo"}, {Name: "web", Runner: "vitest"}}}
	two := []checkspec.Command{shell("cargo test"), shell("npx vitest run")}
	for name, row := range map[string]struct {
		spec     checkspec.Spec
		commands []checkspec.Command
		want     string
	}{
		"typed steps":                 {typed, two, "tests: core/cargo, web/vitest"},
		"steps that are not the same": {typed, two[:1], "tests: cargo test/other"},
		"commands of another check":   {checkspec.Spec{ID: "rust-quality"}, two, "rust-quality: cargo test 1/2/other, npx vitest 2/2/other"},
		"one command":                 {checkspec.Spec{ID: "rust-quality"}, two[:1], "rust-quality: cargo test/other"},
	} {
		t.Run(name, func(t *testing.T) {
			plan := NewPlan("o/r", row.spec, row.commands, nil)
			var names []string
			for _, one := range plan.steps {
				names = append(names, one.name+"/"+one.runner)
			}
			if got := plan.lane + ": " + strings.Join(names, ", "); got != row.want {
				t.Errorf("%s, want %s", got, row.want)
			}
		})
	}
}

func TestTheEndOfAStepIsRememberedAsInPython(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	number := func(value any) *int {
		if value == nil {
			return nil
		}
		return new(int(value.(float64)))
	}
	for at, row := range readGolden(t).Ends {
		repository := fmt.Sprint("O/r", at) // a file entry of its own
		runner, before, code := row[0].(string), number(row[1]), *number(row[2])
		totals, key := &Totals{}, StepKey(repository, testsLane, "s")
		if before != nil {
			totals.Remember(key, *before)
		}
		plan := NewPlan(repository, checkspec.Spec{ID: "project-tests", Steps: []checkspec.Step{{Name: "s", Runner: runner}, {Name: "t", Runner: "go"}}},
			[]checkspec.Command{shell("x"), shell("y")}, totals)
		if !reflect.DeepEqual(plan.steps[0].total, before) {
			t.Errorf("%v: starts with %v", row, plan.steps[0].total)
		}
		counter, _ := plan.Begin(0, "/nonexistent")
		counter.tally = tally{*number(row[3]), *number(row[4])}
		expected := plan.End(code, counter)
		if got := totals.Count(key); expected != 0 || !reflect.DeepEqual(got, number(row[5])) || plan.done != *number(row[6]) || *plan.steps[0].total != *number(row[7]) {
			t.Errorf("%v: remembered %v, done %d, total %d, expected %d", row, got, plan.done, *plan.steps[0].total, expected)
		}
		if err := totals.Err(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOnlyAListedTotalIsExpected(t *testing.T) {
	t.Parallel()
	for listed, want := range map[bool]int{true: 9, false: 0} {
		plan := &Plan{lane: testsLane, steps: []step{{name: "s", runner: "go", total: new(9), listed: listed}}}
		counter, _ := plan.Begin(0, "")
		counter.Line("--- PASS: TestA (0.00s)")
		if got := plan.End(0, counter); got != want {
			t.Errorf("listed %v: %d, want %d", listed, got, want)
		}
	}
}

// TestAnAnnouncedTotalIsNotExpected: pytest's plugin tells its total while the step runs; only a listing before it counts.
func TestAnAnnouncedTotalIsNotExpected(t *testing.T) {
	t.Parallel()
	for listed, want := range map[bool]int{false: 0, true: 10} {
		plan := &Plan{lane: testsLane, steps: []step{{name: "s", runner: "pytest", total: new(10), listed: listed, whole: true}}}
		counter, _ := plan.Begin(0, "")
		counter.Line(`::ci-scope-progress:: {"version": 1, "step": "pytest", "current": 1, "total": 7}`)
		if total := plan.total(); total == nil || *total != 7 {
			t.Fatalf("the announced total was not taken: %v", total)
		}
		if got := plan.End(0, counter); got != want {
			t.Errorf("listed %v: %d, want %d", listed, got, want)
		}
	}
}

func TestAFinishedStepCountsExactlyWhatItRan(t *testing.T) {
	t.Parallel()
	plan := &Plan{lane: testsLane, steps: []step{{name: "v"}, {name: "a", total: new(5)}, {name: "b", total: new(9)}}}
	for at, row := range []struct {
		done, total int
		approximate bool
	}{{0, 14, true}, {3, 12, true}, {9, 12, false}} {
		counter, _ := plan.Begin(at, "")
		counter.done = row.done
		plan.End(0, counter)
		if total := plan.total(); total == nil || *total != row.total || plan.approximate() != row.approximate {
			t.Errorf("after step %d: %v, approximate %v, want %+v", at, total, plan.approximate(), row)
		}
	}
}

// TestChecksThatRunAtOnceShareNothing is for the race detector too.
func TestChecksThatRunAtOnceShareNothing(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	totals := &Totals{}
	var all sync.WaitGroup
	for at := range 8 {
		all.Go(func() {
			id := fmt.Sprint("check-", at)
			plan := NewPlan("o/r", checkspec.Spec{ID: id}, []checkspec.Command{shell("a"), shell("b")}, totals)
			for index := range 2 {
				counter, _ := plan.Begin(index, "")
				for range 100 * (at + 1) {
					counter.Line("test a ... ok")
				}
				plan.End(0, counter)
			}
			if plan.done != 200*(at+1) {
				t.Errorf("%s counted %d", id, plan.done)
			}
		})
	}
	all.Wait()
	for at := range 8 {
		for _, name := range []string{"a 1/2", "b 2/2"} {
			if got := totals.Count(StepKey("o/r", fmt.Sprint("check-", at), name)); got == nil || *got != 100*(at+1) {
				t.Errorf("check-%d %s: remembered %v", at, name, got)
			}
		}
	}
	if err := totals.Err(); err != nil {
		t.Error(err)
	}
}

func TestAStepDoesNotExpectTheTotalOfTheOneBefore(t *testing.T) {
	t.Parallel()
	plan := &Plan{lane: testsLane, steps: []step{{name: "a", total: new(9), listed: true}, {name: "b", total: new(4)}}}
	for at, want := range []int{9, 0} {
		counter, _ := plan.Begin(at, "")
		if got := plan.End(0, counter); got != want {
			t.Errorf("step %d: %d, want %d", at, got, want)
		}
	}
}

func TestAMarkerIsPlacedInItsCommand(t *testing.T) {
	t.Parallel()
	for commands, want := range map[int]string{1: "lint - - ", 2: "b 2/2 - - lint"} {
		plan := NewPlan("o/r", checkspec.Spec{ID: "rust-quality"}, []checkspec.Command{shell("a"), shell("b")}[:commands], nil)
		counter, _ := plan.Begin(commands-1, "")
		if got := text(counter.Line(`::ci-scope-progress:: {"step": "lint"}`)); got != want {
			t.Errorf("%d commands: %q, want %q", commands, got, want)
		}
	}
}
