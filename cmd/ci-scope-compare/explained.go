// The explained differences: what the owner accepted as intended, matched as narrowly as possible.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

//go:embed explained.json
var builtInExplained []byte

// entry is one explained difference. Without the owner's date it explains nothing yet.
type entry struct {
	ID       string  `json:"id"`
	What     matcher `json:"what"`
	Reason   string  `json:"reason"`
	Task     string  `json:"task"`
	Approved *string `json:"approvedByOwner"`
}

const (
	sideOld = "old"
	sideNew = "new"
)

// matcher rewrites a difference: it is explained when nothing but what the pattern covers differs. A reason that is true
// of one run path only names its side: the same text on the other side stays a difference. An
// entry without fields is about something this tool never compares; it is listed for the reader.
type matcher struct {
	Side    string   `json:"side,omitempty"` // "old" or "new": rewrites only that one; "" is both
	Fields  []string `json:"fields"`
	Check   string   `json:"check,omitempty"` // "" is any
	Modes   []string `json:"modes,omitempty"` // none is any
	Pattern string   `json:"pattern,omitempty"`
	With    string   `json:"with,omitempty"`
	Rewrite string   `json:"rewrite,omitempty"` // instead of a pattern: only rewritePythonTimeout

	pattern *regexp.Regexp
}

func loadExplained(path string) ([]entry, error) {
	raw := builtInExplained
	if path != "" {
		var err error
		if raw, err = os.ReadFile(path); err != nil {
			return nil, err
		}
	}
	var entries []entry
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entries); err != nil {
		return nil, fmt.Errorf("explained differences: %w", err)
	}
	seen := map[string]bool{}
	for at := range entries {
		if err := entries[at].check(); err != nil {
			return nil, fmt.Errorf("explained difference %q: %w", entries[at].ID, err)
		}
		if seen[entries[at].ID] {
			return nil, fmt.Errorf("explained difference %q is there twice", entries[at].ID)
		}
		seen[entries[at].ID] = true
	}
	return entries, nil
}

// ordinary are texts of several lengths as a run may show them. An entry that keeps nothing of one would explain anything.
var ordinary = []string{
	"k", "ok 3.", "2 of 3 tests failed: b", "src/a_test.go:41: got \"1, 2\", want 3 (+2 more); see log #7 [ok]",
	strings.Repeat("CI Scope: FAILED - lint: a.py:7 is 612 lines long; ", 4),
}

// shaped are such texts of the fields that have a form of their own. Their names are nobody's: an entry may be about a tool.
var shaped = map[string]string{
	fieldCalls:    compact(call{Tool: "sample", Args: []string{"--root", "<root>", "a b"}, Dir: "<root>/sub", Env: map[string]string{"A": "1"}}),
	fieldActivity: `{"check":"sample","current":3,"state":"running","step":"some step (agent) 1/2","total":9}`,
	fieldPosts:    `/api/ci/v2/sample {"list":["a","b"],"number":2}`,
	fieldResult:   `{"detail":"2 of 3 failed","id":"sample","status":"failed"}`,
	fieldExcerpt:  "FAILED sample 1\n    got 2, want 3\n\nexit status 1",
}

func (e *entry) check() error {
	if e.ID == "" || e.Reason == "" || e.Task == "" {
		return errors.New("needs an id, a reason and a task")
	}
	if e.Approved != nil {
		if _, err := time.Parse(time.DateOnly, *e.Approved); err != nil {
			return errors.New("approvedByOwner is a date like 2026-12-31, or null")
		}
	}
	if !slices.Contains([]string{"", sideOld, sideNew}, e.What.Side) {
		return fmt.Errorf("there is no side %q", e.What.Side)
	}
	if len(e.What.Fields) == 0 {
		if e.What.Pattern+e.What.Rewrite != "" {
			return errors.New("has a pattern but no field")
		}
		return nil
	}
	for _, name := range e.What.Fields {
		if !slices.Contains(fields, name) {
			return fmt.Errorf("there is no field %q", name)
		}
	}
	for _, name := range e.What.Modes {
		if !slices.Contains(modeNames(), name) {
			return fmt.Errorf("there is no mode %q", name)
		}
	}
	if e.What.Rewrite != "" {
		if e.What.Rewrite != rewritePythonTimeout || e.What.Pattern+e.What.With != "" {
			return errors.New("the only rewrite is " + rewritePythonTimeout + ", without a pattern")
		}
		return nil
	}
	pattern, err := regexp.Compile(e.What.Pattern)
	if err != nil {
		return err
	}
	e.What.pattern = pattern
	return e.What.broad()
}

// broad is an error for a replacement that names no group of the pattern, and for a pattern that takes a sample away.
func (m matcher) broad() error {
	if m.pattern.MatchString("") {
		return errors.New("the pattern matches everything")
	}
	const mark = "\x00"
	groups := slices.Repeat([]int{0, len(mark)}, m.pattern.NumSubexp()+1)
	for _, part := range strings.Split(strings.ReplaceAll(m.With, "$$", " "), "$")[1:] {
		if !bytes.HasPrefix(m.pattern.ExpandString(nil, "$"+part, mark, groups), []byte(mark)) {
			return fmt.Errorf("with: $%s names no group of the pattern; a dollar sign is $$", part)
		}
	}
	samples := slices.Clone(ordinary)
	for _, name := range m.Fields {
		samples = append(samples, shaped[name])
	}
	for _, text := range samples {
		if text != "" && !m.keeps(text) {
			return errors.New("the pattern matches everything")
		}
	}
	return nil
}

// keeps says whether a rewritten text still has something of its own: the fixed words of the replacement are not.
func (m matcher) keeps(text string) bool {
	rest, end := "", 0
	for _, found := range m.pattern.FindAllStringSubmatchIndex(text, -1) {
		own := m.pattern.ExpandString(nil, m.With, text, found)
		fixed := m.pattern.ExpandString(nil, m.With, text, slices.Repeat([]int{-1}, len(found)))
		if !slices.EqualFunc(bytes.Fields(own), bytes.Fields(fixed), bytes.Equal) {
			return true
		}
		rest, end = rest+text[end:found[0]], found[1]
	}
	return strings.TrimSpace(rest+text[end:]) != ""
}

func (m matcher) covers(d difference, mode string) bool {
	return slices.Contains(m.Fields, d.Field) && (m.Check == "" || m.Check == d.Check) &&
		(len(m.Modes) == 0 || slices.Contains(m.Modes, mode))
}

func (m matcher) rewrite(text string) string {
	if m.Rewrite != "" {
		return pythonTimeout(text)
	}
	return m.pattern.ReplaceAllString(text, m.With)
}
