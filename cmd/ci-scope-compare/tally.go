// The numbers of the table in the summary.
package main

import (
	"slices"
)

// counts is one cell of the table: how many runs of a check in a mode ended which way.
type counts struct{ same, explained, unexplained, errors int }

type cell struct{ check, mode string }

// tally puts every run of a check in one column: the worst of its differences.
func (r report) tally() (cells map[cell]*counts, order []string) {
	cells = map[cell]*counts{}
	for at, u := range r.units {
		got := r.outcomes[at]
		if r.missed(at) {
			continue
		}
		order = union(order, got.checks)
		for _, check := range got.checks {
			key := cell{check, u.mode.name}
			if cells[key] == nil {
				cells[key] = &counts{}
			}
			mine := slices.DeleteFunc(slices.Clone(got.found), func(d judged) bool { return d.Check != check })
			switch {
			case got.err != "":
				cells[key].errors++
			case len(mine) == 0:
				cells[key].same++
			case slices.ContainsFunc(mine, func(d judged) bool { return !d.explained }):
				cells[key].unexplained++
			default:
				cells[key].explained++
			}
		}
	}
	return cells, order
}
