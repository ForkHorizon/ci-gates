// Tests that a step which runs twice counts once: neither the count nor the total keeps its first run.
package teststep

import (
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
)

func TestAStepThatRunsAgainCountsOnce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	steps := []checkspec.Step{{Name: "one", Runner: "go"}, {Name: "two", Runner: "go"}}
	commands := []checkspec.Command{{Argv: []string{"one"}}, {Argv: []string{"two"}}}
	plan := NewPlan("o/r", checkspec.Spec{ID: "project-tests", Steps: steps}, commands, &Totals{})
	ten := 10
	plan.steps[0].total, plan.steps[0].listed = new(1), true
	plan.steps[1].total, plan.steps[1].listed = &ten, true
	first, _ := plan.Begin(0, t.TempDir())
	first.Line("--- PASS: TestA (0s)")
	plan.End(0, first)

	second, _ := plan.Begin(1, t.TempDir())
	for range 4 {
		second.Line("--- PASS: TestB (0s)")
	}
	plan.End(1, second)
	again, begun := plan.Again(t.TempDir())
	if begun == nil || begun.Detail != "two · go · 1/11 so far" {
		t.Errorf("the second run begins with %+v", begun)
	}
	event := again.Line("--- PASS: TestB (0s)")
	if event == nil || *event.Current != 2 || event.Total == nil || *event.Total != 11 {
		t.Errorf("its first test is %+v", event)
	}
	if expected := plan.End(0, again); expected != 10 {
		t.Errorf("%d tests expected", expected)
	}
}
