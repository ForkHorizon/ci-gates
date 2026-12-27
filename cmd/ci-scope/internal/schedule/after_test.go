// Checks that wait for others.
package schedule

import (
	"slices"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

func TestACheckStartsWhenThoseItWaitsForHaveEndedPassedOrNot(t *testing.T) {
	r, sent := runner(t), &events{}
	r.Activity = sent
	log := t.TempDir() + "/log"
	line := func(text, end string) string { return "sleep 0.2; echo " + text + " >> " + log + "; " + end }
	last := check("last", sh("grep -c . "+log+" | grep -qx 2"))
	last.After = []string{"fails", "passes"}
	// Itself, one behind it and one that is not there: it would wait for ever.
	first := check("first", sh("true"))
	first.After = []string{"first", "last", "none"}
	results := r.Start(t.Context(), []Check{first, check("fails", sh(line("a", "exit 5"))), check("passes", sh(line("b", "exit 0"))), last})
	var states []string
	for _, item := range results {
		states = append(states, item.ID+" "+item.Status)
	}
	if want := []string{"first " + result.Passed, "fails " + result.Failed, "passes " + result.Passed, "last " + result.Passed}; !slices.Equal(states, want) {
		t.Errorf("results %q", states)
	}
}
