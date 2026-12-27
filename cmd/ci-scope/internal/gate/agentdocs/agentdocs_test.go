// What counts as a fact that changes, by line.
package agentdocs

import (
	"slices"
	"strings"
	"testing"
)

func every(int) bool { return true }

func TestScan(t *testing.T) {
	t.Parallel()
	sha := strings.Repeat("a", 40)
	for name, test := range map[string]struct {
		text string
		want []string // "<line>  <rule>"
	}{
		"a date":                        {"Decommissioned 2026-09-14.", []string{"1  no-date"}},
		"a date with points":            {"on 1.12.2026", []string{"1  no-date"}},
		"last updated":                  {"Last updated by the team", []string{"1  no-updated-marker"}},
		"current status":                {"CURRENT STATUS: ok, currently status", []string{"1  no-updated-marker"}},
		"a commit":                      {"pin " + sha, []string{"1  no-commit-sha"}},
		"a longer hash is none":         {"pin " + sha + "a", nil},
		"a pull request":                {"see PR #123", []string{"1  no-pr-number"}},
		"another word before a number":  {"supr #1", nil},
		"an issue without a space":      {"see Issue#4", []string{"1  no-pr-number"}},
		"stable prose":                  {"Run `scripts/check` before committing. Repos talk only over contracts.", nil},
		"two rules in one line":         {"as of 2026-01-01", []string{"1  no-date", "1  no-updated-marker"}},
		"a reason":                      {"Cutover 2026-09-14 <!-- allow-volatile: historical anchor -->", nil},
		"no reason":                     {"Cutover 2026-09-14 <!-- allow-volatile: -->", []string{"1  no-date"}},
		"no reason and no space":        {"Cutover 2026-09-14 <!-- allow-volatile:-->", []string{"1  no-date"}},
		"nothing after the marker":      {"2026-09-14 allow-volatile:\u00a0\x1f ", []string{"1  no-date"}},
		"a reason that starts with --":  {"2026-09-14 allow-volatile: --x", nil},
		"the second marker has it":      {"2026-09-14 allow-volatile: --> allow-volatile: old", nil},
		"the second marker is a reason": {"2026-09-14 allow-volatile: allow-volatile:", nil},
		// Python's \s, \d, \b and splitlines know all of Unicode.
		"a mark that folds to a letter": {"\u0345as of", []string{"1  no-updated-marker"}},
		"a wide space":                  {"as\u00a0of now", []string{"1  no-updated-marker"}},
		"digits of another script":      {"on 20٢٦-٠١-٠٢", []string{"1  no-date"}},
		"a letter before is no edge":    {"é2026-01-01 and 2026-01-01é", nil},
		"a dotless i is an i":           {"see ıssue #1 or İssue #2", []string{"1  no-pr-number"}},
		"every end of line is one":      {"a\u2028b\u0085c\x1cd\fe\r\n2026-01-01", []string{"6  no-date"}},
		"a mark is not a word letter":   {"2026-01-01\u0301", []string{"1  no-date"}},
	} {
		var got []string
		for _, found := range scan(test.text, every) {
			got = append(got, strings.Join(strings.SplitN(found, "  ", 3)[:2], "  "))
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

func TestOnlySelectedLinesAreScanned(t *testing.T) {
	t.Parallel()
	got := scan("old 2026-01-01\nnew 2026-02-02\n", func(line int) bool { return line == 2 })
	if want := []string{"2  no-date  dates go stale; link to a dated source"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
