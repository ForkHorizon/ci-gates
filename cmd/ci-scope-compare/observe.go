// What a side did, in the form that is compared: without what differs between any two runs.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// observation is one side. Paths of the comparison are placeholders; timings are gone.
type observation struct {
	exit    int
	verdict string // all of stdout but the JSON line
	line    string // where the JSON line is, "" without one
	results []item
	version string // of the config
	calls   []string
	posts   []string
	events  map[string][]string // the "@@activity" events by check, "" for the plan; each once
	hit     bool                // a call was answered by the injected rule
	stderr  string              // its end without the events; shown, not compared
}

// macNote is what the verdict line of an agent run says of the Mac: it differs between any two runs.
var macNote = regexp.MustCompile(`^(CI Scope: (?:PASSED|FAILED)) \([^()]*Mac [^()]*\) — `)

func observe(left ended, n normal) (observation, error) {
	n = n.learn(string(left.stdout), string(left.stderr), string(left.calls))
	seen := observation{exit: left.exit, events: map[string][]string{}}
	var shown []string
	for text := range strings.SplitSeq(strings.TrimSuffix(string(left.stdout), "\n"), "\n") {
		if !strings.HasPrefix(text, `{"results"`) {
			shown = append(shown, n.text(macNote.ReplaceAllString(text, "$1 — ")))
			continue
		}
		if seen.line != "" {
			return seen, errors.New("more than one JSON line")
		}
		var err error
		if seen.results, seen.version, err = readLine(text, n); err != nil {
			return seen, fmt.Errorf("the JSON line: %w", err)
		}
		seen.line = fmt.Sprintf("after %d other lines", len(shown))
	}
	seen.verdict = strings.Join(shown, "\n")
	seen.posts = n.texts(left.posts)
	for text := range strings.SplitSeq(string(left.calls), "\n") {
		if text == "" {
			continue
		}
		var made call
		if err := strict([]byte(text), &made); err != nil {
			return seen, fmt.Errorf("the log of the tools: %w", err)
		}
		made.Args, made.Dir = n.texts(made.Args), n.text(filepath.Clean(made.Dir))
		made.Injected = false
		for name, value := range made.Env {
			made.Env[name] = n.text(value)
		}
		seen.calls = append(seen.calls, compact(made))
	}
	return seen, seen.activity(string(left.stderr), n)
}

func strict(raw []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("more than one JSON value")
	}
	return nil
}

const maxStderr = 2000

// activity reads the events. Those of different checks mix, so they are kept by check and compared as sets. A run looks
// at a command's progress from time to time: which counts it sees on the way is chance, only the last one is not.
func (o *observation) activity(stderr string, n normal) error {
	var other []string
	passing := map[string]string{} // by check: the step whose count is its newest event, which a newer one replaces
	for text := range strings.SplitSeq(stderr, "\n") {
		event, found := strings.CutPrefix(text, "@@activity ")
		if !found {
			other = append(other, text)
			continue
		}
		value, err := decode([]byte(event))
		if err != nil {
			return fmt.Errorf("an @@activity event: %w", err)
		}
		fields, _ := value.(map[string]any)
		check, _ := fields["check"].(string)
		step := "" // of a count; the quotes make it another than none
		if counted(fields) {
			step = compact(fields["step"])
		}
		if seen := o.events[check]; step != "" && passing[check] == step {
			o.events[check] = seen[:len(seen)-1]
		}
		o.events[check] = append(o.events[check], n.text(compact(value)))
		passing[check] = step
	}
	for check, seen := range o.events {
		slices.Sort(seen)
		o.events[check] = slices.Compact(seen)
	}
	o.stderr = n.text(strings.TrimSpace(strings.Join(other, "\n")))
	if cut := len(o.stderr) - maxStderr; cut > 0 {
		o.stderr = strings.ToValidUTF8(o.stderr[cut:], "")
	}
	return nil
}

// counted says whether an event tells how far a command is. A count of 0 tells that it starts.
func counted(event map[string]any) bool {
	current, _ := event["current"].(json.Number)
	return event["state"] == "running" && current != "" && current != "0"
}
