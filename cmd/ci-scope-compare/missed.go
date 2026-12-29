// What a report must not count as tested.
package main

import (
	"fmt"
	"strings"
)

// missed says that the run never called what the injected rule answers. What differs all the same stays in the report.
func (r report) missed(at int) bool {
	got := r.outcomes[at]
	return r.injected && got.done && !got.hit && got.err == ""
}

// hits says for each repository how many runs reached the injected rule.
func (r report) hits() string {
	if !r.injected {
		return ""
	}
	var texts []string
	for _, one := range r.work {
		hit, done := 0, 0
		for at, u := range r.units {
			if u.repo.name == one.name && r.outcomes[at].done {
				done++
				if r.outcomes[at].hit {
					hit++
				}
			}
		}
		if done > 0 {
			texts = append(texts, fmt.Sprintf("%s %d of %d", one.name, hit, done))
		}
	}
	return fmt.Sprintf("runs that reached the injected rule: %s; the others do not count as compared", strings.Join(texts, ", "))
}

// missing is how many commits are not compared; one entry may stand for many.
func (p planned) missing() int {
	commits := 0
	for _, left := range p.left {
		commits += 1 + left.more
	}
	return commits
}

func (u uncompared) line(name string) string {
	if u.head == "" {
		return fmt.Sprintf("- %s #%d, %d commits: %s", name, u.pull, u.more+1, u.reason)
	}
	return fmt.Sprintf("- %s #%d %.12s: %s", name, u.pull, u.head, u.reason)
}
