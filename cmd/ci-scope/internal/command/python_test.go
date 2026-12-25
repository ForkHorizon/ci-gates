// Tests that lines, labels, redaction and kept output are Python's (testdata/python.json, written by its code).
package command

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

type golden struct {
	Streams []struct {
		Check, Script string
		Index, Total  int
		Events        []map[string]any
	}
	Labels []struct {
		Argv  []string
		Label string
	}
	Building []struct {
		Line  string
		Event map[string]any
	}
	Markers []struct {
		Line            string
		Single, Several map[string]any
	}
	Redacted []struct{ Text, Want string }
	Kept     []struct {
		Raw  []int
		Want string
	}
}

func readGolden(t *testing.T) (rows golden) {
	t.Helper()
	data, err := os.ReadFile("testdata/python.json")
	if err == nil {
		err = json.Unmarshal(data, &rows)
	}
	if err != nil || len(rows.Streams) < 4 || len(rows.Labels) < 290 || len(rows.Building) < 23 || len(rows.Markers) < 33 ||
		len(rows.Redacted) < 650 || len(rows.Kept) < 400 {
		t.Fatalf("incomplete, error %v", err)
	}
	return rows
}

func TestTheEventStreamEqualsPython(t *testing.T) {
	t.Parallel()
	for _, row := range readGolden(t).Streams {
		t.Run(row.Check, func(t *testing.T) {
			t.Parallel()
			var out syncBuffer
			spec := shell(row.Script)
			spec.Check, spec.Index, spec.Total, spec.Activity = row.Check, row.Index, row.Total, &out
			Run(t.Context(), spec)
			if got := events(t, out.text.String()); !reflect.DeepEqual(got, row.Events) {
				t.Errorf("\n got %v\nwant %v", got, row.Events)
			}
		})
	}
}

func TestLinesAreReadAsPythonReadsThem(t *testing.T) {
	t.Parallel()
	sent := func(line string, total int) map[string]any {
		var out strings.Builder
		r := newRelay(Spec{Check: "c", Index: 1, Total: total, Activity: &out}, "go vet")
		r.line(line)
		r.send()
		if out.Len() == 0 {
			return nil
		}
		return events(t, out.String())[0]
	}
	rows := readGolden(t)
	for _, row := range rows.Markers {
		if row.Single["step"] == "" {
			delete(row.Single, "step")
		}
		if got := sent(row.Line, 1); !reflect.DeepEqual(got, row.Single) {
			t.Errorf("%q\n got %v\nwant %v", row.Line, got, row.Single)
		}
		if got := sent(row.Line, 2); !reflect.DeepEqual(got, row.Several) {
			t.Errorf("%q of several\n got %v\nwant %v", row.Line, got, row.Several)
		}
	}
	for _, row := range rows.Building {
		if row.Event != nil {
			row.Event["check"], row.Event["state"] = "c", "running"
			if row.Event["detail"] == "" {
				delete(row.Event, "detail")
			}
		}
		if got := sent(row.Line, 1); !reflect.DeepEqual(got, row.Event) {
			t.Errorf("%q\n got %v\nwant %v", row.Line, got, row.Event)
		}
	}
}

func TestLabelsEqualPython(t *testing.T) {
	t.Parallel()
	for _, row := range readGolden(t).Labels {
		if got := Label(row.Argv); got != row.Label {
			t.Errorf("%q: %q, want %q", row.Argv, got, row.Label)
		}
	}
}

func TestRedactionEqualsPython(t *testing.T) {
	t.Parallel()
	for _, row := range readGolden(t).Redacted {
		if got := redact(row.Text); got != row.Want {
			t.Errorf("%q: %q, want %q", row.Text, got, row.Want)
		}
	}
	// Python shows these: a letter that is not ASCII touches the secret.
	secret := "ghp_" + strings.Repeat("a", 20)
	if got := redact("ſecret: abc"); got != "[REDACTED]" { // as Python
		t.Error(got)
	}
	if got := redact("é" + secret + " " + secret + "é éBearer abcdefgh"); got != "é[REDACTED] [REDACTED]é é[REDACTED]" {
		t.Error(got)
	}
}

func TestKeptOutputEqualsPython(t *testing.T) {
	t.Parallel()
	for _, row := range readGolden(t).Kept {
		var raw []byte
		for _, value := range row.Raw {
			raw = append(raw, byte(value))
		}
		if got := withoutRedraws(decode(raw)); got != row.Want {
			t.Errorf("%q: %q, want %q", raw, got, row.Want)
		}
	}
}
