// How deep runs are inside each other, and the end of every process a run started.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// runNames holds, in the environment of a go test, one random name for each run it is inside of, outermost
	// first. The number of names is how deep it is, and a run finds what it started by its own name.
	runNames = "CI_SCOPE_MUTATE_RUNS"
	// deepest is what measuring this package needs: go test on it, and its tests' own go test on testdata/weak.
	deepest = 2
)

// nextRun is runNames for a go test started from here, its own name last. A mutant can make the tests of this package
// test the package itself: without an end that fills the machine.
func nextRun() ([]string, error) {
	outer := strings.FieldsFunc(os.Getenv(runNames), func(char rune) bool { return char == '/' })
	if len(outer) >= deepest {
		return nil, fmt.Errorf("go test is not started: it would be inside %d other runs of ci-scope-mutate", len(outer))
	}
	return append(outer, rand.Text()), nil
}

// stopRun ends all that is left of a run: its process group, and what has a group of its own or lost its parent.
// Each process is held before any is killed, so that none can start another one unseen.
func stopRun(group int, name string) {
	held := map[int]bool{}
	for fresh := true; fresh; {
		fresh = false
		for _, pid := range readProcesses().of(group, name) {
			if !held[pid] {
				held[pid], fresh = true, true
				_ = syscall.Kill(pid, syscall.SIGSTOP)
			}
		}
	}
	for pid := range held {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	_ = syscall.Kill(-group, syscall.SIGKILL) // also when ps told nothing
}

// processes is the process table by what ties a process to a run. A run looks its own up and compares nothing: this
// package is measured with itself, and a flipped comparison would kill every other process of the user.
type processes struct {
	byParent, byGroup map[int][]int
	byRun             map[string][]int
}

// readProcesses asks ps. ponytail: macOS hides the environment of its own programs (/bin/sleep), so one of those with
// a group of its own is missed once its parent has ended; watching the tree during the run would find it.
func readProcesses() processes {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	table, _ := exec.CommandContext(ctx, "ps", "axeww", "-o", "pid=,ppid=,pgid=,command=").Output()
	all := processes{map[int][]int{}, map[int][]int{}, map[string][]int{}}
	for line := range bytes.Lines(table) {
		var pid, parent, group int
		if _, err := fmt.Sscan(string(line), &pid, &parent, &group); err != nil {
			continue
		}
		all.byParent[parent] = append(all.byParent[parent], pid)
		all.byGroup[group] = append(all.byGroup[group], pid)
		for _, word := range strings.Fields(string(line)) {
			if names, found := strings.CutPrefix(word, runNames+"="); found {
				for name := range strings.SplitSeq(names, "/") {
					all.byRun[name] = append(all.byRun[name], pid)
				}
			}
		}
	}
	return all
}

// of gives the processes of a run: by its group and name, and from those on their children and groups.
func (p processes) of(group int, name string) []int {
	seen := map[int]bool{}
	for next := slices.Concat(p.byGroup[group], p.byRun[name]); len(next) > 0; next = next[1:] {
		if pid := next[0]; !seen[pid] {
			seen[pid] = true
			next = slices.Concat(next, p.byParent[pid], p.byGroup[pid])
		}
	}
	return slices.Collect(maps.Keys(seen))
}
