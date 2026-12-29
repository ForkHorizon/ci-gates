// The comparison of two observations, field by field.
package main

import (
	"slices"
	"strconv"
)

// wholeRun stands in the place of a check id for what belongs to no check.
const wholeRun = "(run)"

// The compared fields.
const (
	fieldExit         = "exit"
	fieldVerdict      = "verdict"
	fieldLine         = "jsonLine" // its place in the output
	fieldVersion      = "configVersion"
	fieldOrder        = "order"  // of the results
	fieldResult       = "result" // one side has no result for the check
	fieldStatus       = "status"
	fieldDetail       = "detail"
	fieldDeferred     = "deferred"
	fieldUnstructured = "unstructured"
	fieldExcerpt      = "excerpt"
	fieldCalls        = "calls"
	fieldPosts        = "posts"
	fieldActivity     = "activity"
)

var fields = []string{
	fieldExit, fieldVerdict, fieldLine, fieldVersion, fieldOrder, fieldResult, fieldStatus, fieldDetail, fieldDeferred,
	fieldUnstructured, fieldExcerpt, fieldCalls, fieldPosts, fieldActivity,
}

// difference is one field that is not the same: what only the old and what only the new side has.
type difference struct {
	Check string   `json:"check"`
	Field string   `json:"field"`
	Old   []string `json:"old"`
	New   []string `json:"new"`
}

type comparison struct {
	checks []string // every check either side named, first the whole run
	found  []difference
}

func (c *comparison) add(check, field string, before, after []string) {
	if before, after = apart(before, after); len(before)+len(after) > 0 {
		c.found = append(c.found, difference{check, field, before, after})
	}
}

func (c *comparison) one(check, field, before, after string) {
	c.add(check, field, []string{before}, []string{after})
}

func compare(before, after observation) comparison {
	c := comparison{checks: []string{wholeRun}}
	c.one(wholeRun, fieldExit, strconv.Itoa(before.exit), strconv.Itoa(after.exit))
	c.one(wholeRun, fieldVerdict, before.verdict, after.verdict)
	c.one(wholeRun, fieldLine, before.line, after.line)
	if before.line != "" && after.line != "" {
		c.one(wholeRun, fieldVersion, before.version, after.version)
	}
	c.results(before.results, after.results)
	c.add(wholeRun, fieldCalls, before.calls, after.calls)
	c.add(wholeRun, fieldPosts, before.posts, after.posts)
	for _, check := range union(keys(before.events), keys(after.events)) {
		at := check
		if check == "" {
			at = wholeRun
		}
		c.checks = union(c.checks, []string{at})
		c.add(at, fieldActivity, before.events[check], after.events[check])
	}
	return c
}

func keys(events map[string][]string) []string {
	found := make([]string, 0, len(events))
	for name := range events {
		found = append(found, name)
	}
	slices.Sort(found)
	return found
}

func (c *comparison) results(before, after []item) {
	first, second := ids(before), ids(after)
	c.checks = append(c.checks, union(first, second)...)
	if len(before) == len(after) && !slices.Equal(first, second) && slices.Equal(slices.Sorted(slices.Values(first)), slices.Sorted(slices.Values(second))) {
		c.found = append(c.found, difference{wholeRun, fieldOrder, first, second})
	}
	for _, id := range union(first, second) {
		old, new := of(before, id), of(after, id)
		if len(old) != 1 || len(new) != 1 { // also a check that is there twice
			c.add(id, fieldResult, texts(old), texts(new))
			continue
		}
		for _, name := range itemFields {
			c.one(id, name, old[0].fields[name], new[0].fields[name])
		}
	}
}

func ids(results []item) []string {
	found := make([]string, 0, len(results))
	for _, one := range results {
		found = append(found, one.id)
	}
	return found
}

func of(results []item, id string) []item {
	return slices.DeleteFunc(slices.Clone(results), func(one item) bool { return one.id != id })
}

func texts(results []item) []string {
	found := make([]string, 0, len(results))
	for _, one := range results {
		found = append(found, one.whole)
	}
	return found
}

// union is a, then what only b has, each once.
func union(a, b []string) []string {
	var found []string
	for _, text := range slices.Concat(a, b) {
		if !slices.Contains(found, text) {
			found = append(found, text)
		}
	}
	return found
}

// apart takes away what both have, as often as both have it, whatever the order.
func apart(before, after []string) (onlyBefore, onlyAfter []string) {
	onlyAfter = slices.Sorted(slices.Values(after))
	for _, text := range slices.Sorted(slices.Values(before)) {
		if at, found := slices.BinarySearch(onlyAfter, text); found {
			onlyAfter = slices.Delete(onlyAfter, at, at+1)
		} else {
			onlyBefore = append(onlyBefore, text)
		}
	}
	return append([]string{}, onlyBefore...), append([]string{}, onlyAfter...) // [] and not null in the report
}
