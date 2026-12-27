// What a gate inside this process may tell the agent.
package command

import (
	"bytes"
	"testing"
)

func TestAGateEventIsRedactedAndHasOnlyWhatAMarkerMayHave(t *testing.T) {
	for _, row := range []struct {
		reported map[string]any
		want     string
	}{
		{map[string]any{"step": "reading", "detail": "/Users/x/a.go token=abc", "current": 1, "total": 20},
			`{"check":"c","state":"running","step":"reading","current":1,"total":20,"detail":"[REDACTED_PATH] [REDACTED]"}`},
		{map[string]any{"step": "/Users/x/a.go", "current": "5", "total": -1, "detail": 3, "check": "other", "state": "passed", "more": true},
			`{"check":"c","state":"running","step":"[REDACTED_PATH]"}`},
		{map[string]any{"step": "x", "current": 1.5, "total": func() {}}, `{"check":"c","state":"running","step":"x"}`},
		{map[string]any{"detail": "no step"}, ""},
		{map[string]any{"step": func() {}}, ""},
		{nil, ""},
	} {
		var sent bytes.Buffer
		if event := GateEvent("c", row.reported); event != nil {
			Emit(&sent, event)
		}
		want := row.want
		if want != "" {
			want = "@@activity " + want + "\n"
		}
		if sent.String() != want {
			t.Errorf("%v: %q, want %q", row.reported, sent.String(), want)
		}
	}
}
