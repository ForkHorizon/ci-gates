// One step that failed, its second run, and what the check's detail says of them.
package machine

import (
	"fmt"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// How the second run of a test step ended.
const (
	Passed      = "passed"
	NotAccepted = "not-accepted" // it ended well, but does not show that the failed tests can pass
	Failed      = "failed"
	Stopped     = "stopped" // it gave no result: its time was over, or the whole run was stopped
)

// Failure is one step that failed, and its second run when it had one.
type Failure struct {
	Check   string  `json:"check"`
	Step    int     `json:"step"`  // the command's place in the check, from 1; 0: a gate inside this process
	Tests   bool    `json:"tests"` // the output names a test that failed
	Ran     int     `json:"ran"`   // tests that passed or failed
	Reading Reading `json:"machine"`
	Named   string  `json:"named,omitempty"`   // the failed tests and what they said, in at most NamedLimit bytes
	NoRerun string  `json:"noRerun,omitempty"` // why it did not run again, though the Mac was overloaded
	Rerun   *Rerun  `json:"rerun,omitempty"`
}

// The agent sends 240 bytes of a check's detail. NamedLimit leaves room for the readings beside the tests.
const (
	DetailLimit = 240
	NamedLimit  = 100
)

// Rerun is the second run of a step.
type Rerun struct {
	Status       string  `json:"status"`
	Reason       string  `json:"reason,omitempty"` // why it was not accepted or gave no result
	Ran          int     `json:"ran"`
	FirstFailure string  `json:"firstFailure"` // the detail of the run before it
	Reading      Reading `json:"machine"`      // at its end
}

func (f Failure) passed() bool { return f.Rerun != nil && f.Rerun.Status == Passed }

// last is the reading that belongs to the result: that of the second run when its failure counts.
func (f Failure) last() Reading {
	if f.Rerun != nil && f.Rerun.Status == Failed {
		return f.Rerun.Reading
	}
	return f.Reading
}

// excused says whether the Mac may be why the check failed: a run with test results, and an overloaded Mac each time it failed.
func (f Failure) excused() bool { return f.Tests && f.Reading.Overloaded() && f.last().Overloaded() }

func (f Failure) name() string {
	if f.Step == 0 {
		return f.Check
	}
	return fmt.Sprintf("%s:%d", f.Check, f.Step)
}

// Detail is what the detail of a check says of the second run, or of why there was none.
func (f Failure) Detail() string {
	if f.NoRerun != "" {
		return "no rerun: " + result.Fit(f.NoRerun, NamedLimit)
	}
	if f.Rerun == nil {
		return ""
	}
	switch f.Rerun.Status {
	case Passed:
		return fmt.Sprintf("unstable under load: %s; at %s; rerun passed at %s", f.Named, f.Reading.short(), f.Rerun.Reading.short())
	case NotAccepted:
		return "rerun not accepted: " + result.Fit(f.Rerun.Reason, NamedLimit)
	case Failed:
		return "failed twice; first failure: " + f.Named
	}
	return "the rerun " + f.Rerun.Reason
}

// After puts it behind the failure that the check reports, whose text is cut so that both reach the server.
func After(failure, note string) string {
	note = "; " + note
	limit := DetailLimit - len(note)
	short := failure
	for keep := limit; len(short) > limit && keep > 0; keep -= max(1, (len(short)-limit)/4) {
		short = result.Clip(failure, keep)
	}
	return short + note
}
