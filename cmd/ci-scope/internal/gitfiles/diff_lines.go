// The numbers of new lines, and how they are read from a diff.
package gitfiles

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// LineSet is the numbers of some lines.
type LineSet struct {
	all  int // every line up to this one
	some map[int]bool
}

// FirstLines is the lines from 1 to count.
func FirstLines(count int) LineSet { return LineSet{all: count} }

// Has says whether the line is in the set.
func (s LineSet) Has(line int) bool { return line >= 1 && line <= s.all || s.some[line] }

// Empty says whether the set has no line.
func (s LineSet) Empty() bool { return s.all == 0 && len(s.some) == 0 }

// addedIn is the new lines of a diff. It splits lines as Python does, so a form feed in the text ends one here though not
// in git, and the numbers after it are off: the same as before the port, until task 292.
func addedIn(diff string) (map[int]bool, error) {
	added := map[int]bool{}
	inHunk, line, before, after := false, 0, 0, 0
	for _, text := range result.SplitLines(diff) {
		if strings.HasPrefix(text, "@@") {
			var err error
			if line, before, after, err = hunkHeader(text); err != nil {
				return nil, err
			}
			inHunk = true
			continue
		}
		if !inHunk || strings.HasPrefix(text, `\`) { // "\ No newline at end of file"
			continue
		}
		switch {
		case strings.HasPrefix(text, "+"):
			added[line] = true
			line++
			after--
		case strings.HasPrefix(text, " "):
			line++
			before--
			after--
		case strings.HasPrefix(text, "-"):
			before--
		}
		inHunk = before > 0 || after > 0
	}
	return added, nil
}

// hunkHeader reads "@@ -<line>,<count> +<line>,<count> @@": the first new line and both counts.
func hunkHeader(text string) (first, before, after int, err error) {
	var old, changed string
	for _, part := range strings.Split(strings.SplitN(text, "@@", 3)[1], " ") {
		if old == "" && strings.HasPrefix(part, "-") {
			old = part
		} else if changed == "" && strings.HasPrefix(part, "+") {
			changed = part
		}
	}
	if old == "" || changed == "" {
		return 0, 0, 0, fmt.Errorf("cannot read the diff at %q", text)
	}
	start, _, _ := strings.Cut(changed[1:], ",")
	first, err = strconv.Atoi(start)
	if err == nil {
		before, err = lineCount(old)
	}
	if err == nil {
		after, err = lineCount(changed)
	}
	return first, before, after, err
}

// lineCount is the count in "-<line>,<count>", which is 1 when it is left out.
func lineCount(lines string) (int, error) {
	if _, count, given := strings.Cut(lines, ","); given {
		return strconv.Atoi(count)
	}
	return 1, nil
}
