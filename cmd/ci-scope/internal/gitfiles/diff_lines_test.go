// The new lines in a diff. The first two rows are the cases of the Python tests.
package gitfiles

import (
	"maps"
	"slices"
	"testing"
)

func TestLinesOfADiff(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		diff string
		want []int
	}{
		"only added lines":                 {"@@ -2,2 +2,3 @@\n-old\n+one\n+two\n same\n@@ -9 +11,0 @@\n-removed\n", []int{2, 3}},
		"a line that starts with ++":       {"--- a/s.js\n+++ b/s.js\n@@ -1 +1 @@\n-old\n+++counter;\n", []int{1}},
		"no end of line":                   {"@@ -1 +1,2 @@\n-a\n\\ No newline at end of file\n+a\n+b\n\\ No newline at end of file\n", []int{1, 2}},
		"lines between them":               {"@@ -1,2 +1,4 @@\n same\n+a\n same\n+b\n", []int{2, 4}},
		"a form feed ends a line":          {"@@ -0,0 +1,2 @@\n+a\f+b\n+c\n", []int{1, 2}},
		"a carriage return alone too":      {"@@ -0,0 +1,3 @@\n+a\rx\n+b\n+c\n", []int{1, 2, 3}},
		"a header inside of a line":        {"@@ -0,0 +1,2 @@\n+a\f@@ -1 +40 @@\n+b\n", []int{1, 40}},
		"text after the counted lines":     {"@@ -0,0 +5 @@\n+a\n+not a line\n", []int{5}},
		"a mark after a header of nothing": {"@@ -1,0 +4,0 @@\n\\ x\n+a\n", []int{4}},
		"a count of the old lines only":    {"@@ -x,1 +7 @@\n-a\n+b\n", []int{7}},
	} {
		got, err := addedIn(test.diff)
		if sorted := slices.Sorted(maps.Keys(got)); err != nil || !slices.Equal(sorted, test.want) {
			t.Errorf("%s: %v and error %v, want %v", name, sorted, err, test.want)
		}
	}
	for _, broken := range []string{"@@", "@@ -1 @@", "@@ +1 @@", "@@ -1 +x @@", "@@ -1,x +1 @@", "@@ -1 +1, @@", "@@ -1 +99999999999999999999 @@"} {
		if got, err := addedIn(broken + "\n+a\n"); err == nil {
			t.Errorf("%q: %v and no error", broken, got)
		}
	}
}
