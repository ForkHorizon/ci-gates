// The blocks of a file and their copies.
package textduplicates

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// block is a window of significant lines, from its first line number to its last.
type block struct {
	path       string
	start, end int
}

type match struct{ added, other block }

// merged joins matches of the same two files whose new lines overlap.
func merged(matches []match) []string {
	slices.SortFunc(matches, func(a, b match) int {
		return cmp.Or(
			strings.Compare(a.added.path, b.added.path), strings.Compare(a.other.path, b.other.path),
			a.added.start-b.added.start, a.added.end-b.added.end, a.other.start-b.other.start, a.other.end-b.other.end,
		)
	})
	var joined []match
	for _, next := range matches {
		if len(joined) > 0 {
			last := &joined[len(joined)-1]
			if last.added.path == next.added.path && last.other.path == next.other.path && next.added.start <= last.added.end {
				last.added.end, last.other.end = max(last.added.end, next.added.end), max(last.other.end, next.other.end)
				continue
			}
		}
		joined = append(joined, next)
	}
	findings := make([]string, 0, len(joined))
	for _, found := range joined {
		findings = append(findings, found.added.String()+"  duplicates  "+found.other.String())
	}
	return findings
}

func (b block) String() string { return fmt.Sprintf("%s:%d-%d", b.path, b.start, b.end) }
