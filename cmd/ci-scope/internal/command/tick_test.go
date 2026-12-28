// Tests the hook for progress that is not in the output, and the start that is told before Run.
package command

import (
	"reflect"
	"sync/atomic"
	"testing"
)

func TestTheTickOfARunningCommandIsSent(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	var asked atomic.Int32
	spec := shell("echo line; sleep 0.3")
	spec.Index, spec.Total, spec.Activity, spec.Announced = 2, 2, &out, true
	spec.Line = func(string) *Event { return &Event{Step: "line"} }
	var printed atomic.Bool
	line := spec.Line
	spec.Line = func(text string) *Event { printed.Store(true); return line(text) }
	spec.Tick = func() *Event {
		if !printed.Load() { // the shell may be slow to start
			return nil
		}
		asked.CompareAndSwap(0, 2) // the first look after the line answers: a throttled machine may make no other
		if asked.Add(1); asked.Load() != 3 {
			return nil
		}
		return &Event{Step: "tests", Current: new(3), Total: new(9), Approx: true, Detail: "token=abc"}
	}
	Announce(spec)
	Run(t.Context(), spec)
	want := []map[string]any{
		{"check": "check", "state": "running", "step": "echo line 2/2"},
		{"check": "check", "state": "running", "step": "line"},
		{"check": "check", "state": "running", "step": "tests", "current": 3.0, "total": 9.0, "approx": true, "detail": "[REDACTED]"},
	}
	if got := events(t, out.text.String()); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	asked.Store(0)
	spec.Activity = nil
	if Run(t.Context(), spec); asked.Load() != 0 {
		t.Error("asked though nobody listens")
	}
}

// TestTheLastTickIsSent: a command that ends at once is looked at only after its end.
func TestTheLastTickIsSent(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	spec := shell("true")
	spec.Activity, spec.Tick = &out, func() *Event { return &Event{Step: "last"} }
	Run(t.Context(), spec)
	if got := events(t, out.text.String()); len(got) < 2 || got[len(got)-1]["step"] != "last" {
		t.Errorf("%v", got)
	}
}
