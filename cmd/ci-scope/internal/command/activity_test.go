// Tests the "@@activity" events a running command gives.
package command

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// events are the "@@activity" lines, decoded.
func events(t *testing.T, text string) []map[string]any {
	t.Helper()
	got := []map[string]any{}
	for line := range strings.Lines(text) {
		data, found := strings.CutPrefix(line, "@@activity ")
		var event map[string]any
		if err := json.Unmarshal([]byte(data), &event); !found || err != nil {
			t.Fatalf("not an event: %q", line)
		}
		got = append(got, event)
	}
	return got
}

func TestEventsAreSentWhileTheCommandRuns(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	lines := make(chan string, 9)
	spec := shell(`echo '::ci-scope-progress::{"step":"lint","current":2}'; exec sleep 60`)
	spec.Activity = writer(func(text string) {
		if lines <- text; strings.Contains(text, "lint") {
			stop() // the command ends only because its event came
		}
	})
	if got := Run(ctx, spec); got.Ended != KilledTime || got.Finished.Sub(got.Started) > 50*time.Second {
		t.Errorf("%+v", got)
	}
	if first, second := <-lines, <-lines; !strings.Contains(first, `"step":"echo"`) || !strings.Contains(second, `"current":2`) {
		t.Errorf("%s%s", first, second)
	}
}

type writer func(text string)

func (w writer) Write(data []byte) (int, error) { w(string(data)); return len(data), nil }

func TestEventsOfParallelChecksDoNotMix(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	var all sync.WaitGroup
	for _, check := range []string{"first", "second"} {
		all.Go(func() {
			spec := shell(`for n in 1 2 3 4; do echo '::ci-scope-progress::{"step":"` + check + `","check":"forged"}'; sleep 0.3; done`)
			spec.Check, spec.Activity = check, &out
			Run(t.Context(), spec)
		})
	}
	all.Wait()
	seen := map[string]int{}
	for _, event := range events(t, out.text.String()) {
		if event["step"] == "for n" {
			continue
		}
		if seen[event["check"].(string)]++; event["check"] != event["step"] {
			t.Errorf("%v", event)
		}
	}
	if seen["first"] == 0 || seen["second"] == 0 || out.writes != strings.Count(out.text.String(), "\n") {
		t.Errorf("%v in %d writes", seen, out.writes)
	}
}

func TestAMarkerCannotSpeakForAnotherCheck(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	spec := shell(`echo '::ci-scope-progress::{"step":"x","check":"protected-files","state":"passed","plan":["a"],"detail":"token=abc /a/b"}'`)
	spec.Activity = &out
	Run(t.Context(), spec)
	want := []map[string]any{
		{"check": "check", "state": "running", "step": "echo"},
		{"check": "check", "state": "running", "step": "x", "detail": "[REDACTED] [REDACTED_PATH]"},
	}
	if got := events(t, out.text.String()); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestAnEventOfTheHookIsSentInstead(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	sent := t.TempDir() + "/sent"
	spec := shell(`echo mine; until [ -e "` + sent + `" ]; do sleep 0.01; done; echo '::ci-scope-progress::{"step":"marker"}'`)
	spec.Index, spec.Total = 2, 2
	spec.Activity = writer(func(text string) {
		if _, _ = out.Write([]byte(text)); strings.Contains(text, "tests") {
			if err := os.WriteFile(sent, nil, 0o600); err != nil {
				t.Error(err)
			}
		}
	})
	spec.Line = func(text string) *Event {
		if text != "mine" {
			return nil
		}
		return &Event{Check: "forged", State: "passed", Step: "tests", Current: new(3), Detail: "secret=abc"}
	}
	Run(t.Context(), spec)
	want := []map[string]any{
		{"check": "check", "state": "running", "step": "echo mine 2/2"},
		{"check": "check", "state": "running", "step": "tests", "current": 3.0, "detail": "[REDACTED]"},
		{"check": "check", "state": "running", "step": "echo mine 2/2", "detail": "marker"},
	}
	if got := events(t, out.text.String()); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

// TestNoCommandHoldsTheListener: a process left behind would keep the agent waiting for the end of the stream.
func TestNoCommandHoldsTheListener(t *testing.T) {
	t.Parallel()
	file, ok := listener().(*os.File)
	if !ok {
		t.Fatal("no listener")
	}
	expect(t, Run(t.Context(), shell(fmt.Sprintf("test -e /dev/fd/%d && echo held; test -e /dev/fd/1 && echo works", file.Fd()))), 0, OK, "works\n")
}

func TestTheHookMayUseItsEventAgain(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	spec := shell(`printf 'one\ntwo\n'`)
	spec.Activity = &out
	var event Event
	spec.Line = func(text string) *Event {
		if event.Step = text; text == "two" {
			return nil
		}
		return &event
	}
	Run(t.Context(), spec)
	if got := events(t, out.text.String()); len(got) != 2 || got[1]["step"] != "one" {
		t.Errorf("%v", got)
	}
}

// TestCompilerLinesWithOtherLetters: \s and \b are Python's.
func TestCompilerLinesWithOtherLetters(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]string{
		"CompileC 1\u2003/a/b.o x.cpp":               "",
		"CompileC /a/b.o x.cpp\u00e9":                "",
		"CompileC /a/b.o src/x.cpp normal":           "x.cpp",
		"[3/10] Linking \x1c/a/b\x1c":                "Linking b",
		"[3/10] Linking\u00e9 b":                     "",
		"[3/10] Linking":                             "Linking",
		"CompileSwift normal arm64 /a/b.swift\u00e9": "",
		"CompileSwift normal arm64 /a/b.swift":       "b.swift",
	} {
		got := ""
		if event := building(line); event != nil {
			got = event.Detail
		}
		if got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}

func TestCountsOfAMarker(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]*int{
		"0": new(0), "1000000000": new(1_000_000_000), "1000000001": nil, "-1": nil, "1.0": nil, "1e3": nil, "true": nil,
		`"5"`: nil, "null": nil, "[1]": nil, "99999999999999999999": nil,
	} {
		got := parseMarker(marker + `{"step":"x","current":` + value + `,"total":` + value + `,"detail":7}`)
		if want := (&Event{Step: "x", Current: want, Total: want}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v", value, got)
		}
	}
	if got := building("Building [=] 1000000001/1000000001: x"); got.Current != nil || got.Total != nil || got.Detail != "x" {
		t.Errorf("a compiler's: %+v", got)
	}
}

func TestALongLineIsNoProgress(t *testing.T) {
	t.Parallel()
	line := func(size int) string {
		text := marker + `{"step":"`
		return text + strings.Repeat("x", size-len(text)-2) + `"}`
	}
	if progress(line(maxMarker)) == nil || progress(line(maxMarker+1)) != nil {
		t.Error("the limit is not 4096 bytes")
	}
	// One endless line does not grow the reader.
	sink := capture{line: func(string) {}}
	for range 100 {
		sink.split(make([]byte, 100_000))
	}
	if len(sink.rest) != maxLine {
		t.Errorf("%d bytes kept", len(sink.rest))
	}
}

func TestOnlyTheAgentListens(t *testing.T) {
	for value, want := range map[string]bool{"1": true, "": false, "0": false, "true": false} {
		if t.Setenv("CI_SCOPE_ACTIVITY", value); (Listener() != nil) != want {
			t.Errorf("%q", value)
		}
	}
	Emit(nil, Event{Check: "x"}) // to nobody
	var out strings.Builder
	Emit(&out, Event{Check: "x", State: "passed"})
	if out.String() != `@@activity {"check":"x","state":"passed"}`+"\n" {
		t.Error(out.String())
	}
}

// golden is testdata/python.json, which a throwaway script wrote with the Python code of main. A text is Python's when
// it is the same after decoding; an empty step or detail is as good as none.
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

func percentile(values []time.Duration, percent int) time.Duration {
	slices.Sort(values)
	return values[(len(values)*percent+99)/100-1]
}
