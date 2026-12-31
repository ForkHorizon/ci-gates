// Tests that both runs of a step share the time of one.
package schedule

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

func TestTheSecondRunHasOnlyTheTimeThatIsLeft(t *testing.T) {
	t.Parallel()
	started := time.Now()
	ran := func(took time.Duration) command.Outcome {
		return command.Outcome{Started: started, Finished: started.Add(took)}
	}
	limited, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	soon, cancelSoon := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancelSoon()
	over, end := context.WithCancel(t.Context())
	end()
	for name, row := range map[string]struct {
		ctx    context.Context
		took   time.Duration
		enough bool
	}{
		"half of the limit":      {t.Context(), command.TimeLimit / 2, true},
		"more than half":         {t.Context(), command.TimeLimit/2 + time.Second, false},
		"a run with time":        {limited, 10 * time.Minute, true},
		"a run with little":      {soon, 10 * time.Minute, false},
		"a run that was stopped": {over, time.Second, false},
	} {
		left, enough := Runner{}.timeLeft(row.ctx, ran(row.took))
		if enough != row.enough || left > command.TimeLimit-row.took {
			t.Errorf("%s: %v, enough %v", name, left, enough)
		}
	}
}

func TestWithoutEnoughTimeThereIsNoSecondRun(t *testing.T) {
	r := flaky(t)
	r.Machine, r.limit = loads(1, 107), 1500*time.Millisecond // the first run takes a second or more: less than that is left
	got := r.Start(t.Context(), []Check{tested("go: sleep 1; " + secondTime + "echo '--- PASS: TestB (0s)'")})[0]
	if failures := r.Machine.Report(t.Context()).Failures; runs(t, r) != 1 || got.Status != result.Failed || len(failures) != 1 || failures[0].Rerun != nil || !strings.HasSuffix(got.Detail, "; no rerun: too little time is left") {
		t.Errorf("%d runs, %+v, %+v", runs(t, r), got, failures)
	}
}

// TestTheSecondRunIsCutOff: it would pass after five times the limit. On a slow machine the first run may leave too little
// time for a second one; then the limit is doubled.
func TestTheSecondRunIsCutOff(t *testing.T) {
	for limit := time.Second; limit < 5*time.Minute; limit *= 2 {
		r := flaky(t)
		r.Machine, r.limit = loads(1, 107), limit
		slow := fmt.Sprintf("sleep %d; echo '--- PASS: TestReal (0s)'", 5*int(limit.Seconds()))
		got := r.Start(t.Context(), []Check{tested("go: " + before(failB+"; exit 1", slow))})[0]
		failures := r.Machine.Report(t.Context()).Failures
		if len(failures) == 1 && failures[0].Rerun == nil {
			continue
		}
		if len(failures) != 1 || failures[0].Rerun.Status != machine.Stopped || got.Status != result.Failed || !strings.Contains(got.Detail, "TestReal") {
			t.Errorf("%+v, %+v", got, failures)
		}
		return
	}
	t.Error("the first run never left time for a second one")
}

// TestAPreparationIsCutOff: it would take ten minutes. On a slow machine the first run and the clean may use up the time
// before it begins; then the limit is doubled.
func TestAPreparationIsCutOff(t *testing.T) {
	for limit := time.Second; limit < 5*time.Minute; limit *= 2 {
		r := flaky(t)
		r.Machine, r.limit = loads(1, 107), limit
		install := check("web-quality", sh("[ ! -f \"$RUNS\" ] || sleep 600"))
		tests := tested("go: " + secondTime)
		tests.After = []string{"web-quality"}
		got := r.Start(t.Context(), []Check{install, tests})
		if strings.HasSuffix(got[1].Detail, "; no rerun: too little time is left") || strings.HasSuffix(got[1].Detail, "; no rerun: the clean ran out of time") {
			continue
		}
		if got[0].Status != result.Passed || got[1].Status != result.Failed || !strings.HasSuffix(got[1].Detail, "; no rerun: web-quality:1, run again after the clean, ran out of time") {
			t.Errorf("%+v", got)
		}
		return
	}
	t.Error("the first run and the clean never left time for the preparation")
}
