// Which entries explain a difference.
package main

import (
	"slices"
	"strings"
)

// judged is a difference with the entries that explain it.
type judged struct {
	difference
	explained bool
	by        []string // when explained; else the entries that would explain it if the owner approved them
}

// judge tries the approved entries first, then all of them.
func judge(d difference, mode string, entries []entry) judged {
	var approved, all []entry
	for _, one := range entries {
		if one.What.covers(d, mode) {
			all = append(all, one)
			if one.Approved != nil {
				approved = append(approved, one)
			}
		}
	}
	if by, same := rewrite(d, approved); same {
		return judged{d, true, by}
	}
	if by, same := rewrite(d, all); same {
		return judged{d, false, by}
	}
	return judged{d, false, nil}
}

// rewrite applies the entries, each to its side or to both, and says whether they are the same then, and which entries changed something.
func rewrite(d difference, entries []entry) (by []string, same bool) {
	before, after := slices.Clone(d.Old), slices.Clone(d.New)
	for _, one := range entries {
		changed := false
		for name, side := range map[string][]string{sideOld: before, sideNew: after} {
			if one.What.Side != "" && one.What.Side != name {
				continue
			}
			for at, text := range side {
				side[at] = one.What.rewrite(text)
				changed = changed || side[at] != text
			}
		}
		if changed {
			by = append(by, one.ID)
		}
	}
	empty := func(text string) bool { return strings.TrimSpace(text) == "" } // a line the entry takes away
	if len(by) > 0 {
		before, after = slices.DeleteFunc(before, empty), slices.DeleteFunc(after, empty)
	}
	before, after = apart(before, after)
	return by, len(before)+len(after) == 0
}
