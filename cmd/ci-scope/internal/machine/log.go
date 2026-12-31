// The readings of one run and what the report says of them.
package machine

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// Log collects the readings of a run from many goroutines. A nil one reads nothing, and then nothing runs twice.
type Log struct {
	Read func(ctx context.Context) Reading // from outside: a test never judges by the Mac it runs on

	started  chan struct{}
	start    Reading
	mu       sync.Mutex
	failures []Failure
}

// NewLog takes the reading at the start of a run, which does not wait for it.
func NewLog(ctx context.Context, read func(ctx context.Context) Reading) *Log {
	log := &Log{Read: read, started: make(chan struct{})}
	go func() {
		defer close(log.started)
		log.start = read(ctx)
	}()
	return log
}

// Failed notes that a check failed without a command, once its commands are known to have noted nothing.
func (l *Log) Failed(ctx context.Context, check string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	known := slices.ContainsFunc(l.failures, func(f Failure) bool { return f.Check == check && !f.passed() })
	l.mu.Unlock()
	if !known {
		l.Add(Failure{Check: check, Reading: l.Read(ctx)})
	}
}

// Add notes a step that failed.
func (l *Log) Add(failure Failure) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failures = append(l.failures, failure)
}

// Report ends the log with a reading of its own.
func (l *Log) Report(ctx context.Context) *Report {
	if l == nil {
		return nil
	}
	<-l.started
	report := &Report{Start: l.start, End: l.Read(ctx), Failures: []Failure{}}
	l.mu.Lock()
	defer l.mu.Unlock()
	report.Failures = append(report.Failures, l.failures...)
	slices.SortStableFunc(report.Failures, func(a, b Failure) int {
		return cmp.Or(cmp.Compare(a.Check, b.Check), cmp.Compare(a.Step, b.Step))
	})
	return report
}

// Report is "machine" in the JSON line of a run.
type Report struct {
	Start    Reading   `json:"start"`
	Failures []Failure `json:"failures"`
	End      Reading   `json:"end"`
}

// Lines are for people: the Mac at the start, at each step that failed, and at the end when one did.
func (r *Report) Lines() []string {
	lines := []string{"Mac at start: " + r.Start.String()}
	for _, failure := range r.Failures {
		line := "Mac when " + failure.name() + " failed: " + failure.Reading.String()
		if failure.Reading.Overloaded() {
			line += " (overloaded)"
		}
		if again := failure.Rerun; again != nil {
			line += "; first failure: " + failure.Named + "; rerun " + again.Status + ": " + again.Reading.String()
			if again.Reason != "" {
				line += "; " + again.Reason
			}
		} else if failure.NoRerun != "" {
			line += "; no rerun: " + failure.NoRerun
		}
		lines = append(lines, line)
	}
	if len(r.Failures) > 0 {
		lines = append(lines, "Mac at the end: "+r.End.String())
	}
	return lines
}

// Note is what the verdict line of a pull request run says of the Mac: that line is all of the readings that reaches the
// server. failed are the checks that did not pass, in the order of the report.
func (r *Report) Note(failed []string) string {
	if len(failed) == 0 {
		return strings.Join(append(r.unstable(), "Mac at start: "+r.Start.String()), "; ")
	}
	var shown *Failure
	excused := true
	for _, check := range failed {
		at := slices.IndexFunc(r.Failures, func(f Failure) bool { return f.Check == check && !f.passed() })
		excused = excused && at >= 0 && r.Failures[at].excused()
		if shown == nil && at >= 0 {
			shown = &r.Failures[at]
		}
	}
	if shown == nil {
		return "Mac at start: " + r.Start.String()
	}
	note := "Mac when "
	if excused {
		note = core.Overload // `ci-scope wait` allows one rerun of the whole check for it
	}
	note += shown.Check + " failed"
	if shown.Rerun != nil && shown.Rerun.Status == Failed {
		note += " twice"
	}
	note += ": " + shown.last().String()
	if r.Start.Load != nil {
		note += "; at start: load " + r.Start.averages()
	}
	return note
}

func (r *Report) unstable() []string {
	count := 0
	for _, failure := range r.Failures {
		if failure.passed() {
			count++
		}
	}
	if count == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%d unstable under load", count)}
}

// JSON is the value of "machine" in the JSON line of a run.
func (r *Report) JSON() (string, error) {
	text, err := json.Marshal(r)
	return string(text), err
}
