// `run`: every planned comparison, some at the same time, in an order that does not depend on how many.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// outcome is what one comparison gave.
type outcome struct {
	checks []string
	found  []judged
	stderr [2]string // of the old and the new side
	err    string    // it could not be compared
	left   bool      // the error is about what a side left behind
	behind string    // of a run that was stopped
	hit    bool      // a call was answered by the injected rule
	done   bool      // false: the tool stopped before
}

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer) (code int, err error) {
	o, err := parseRun(args, stderr)
	if err != nil {
		return 2, err
	}
	entries, err := loadExplained(o.explained)
	if err != nil {
		return 2, err
	}
	stubs, err := loadStubs(o.stubs)
	if err != nil {
		return 2, err
	}
	if _, known := stubs.Injections[o.inject]; o.inject != "" && !known && variants[o.inject] == nil {
		return 2, fmt.Errorf("there is no --inject %s", o.inject)
	}
	work, err := plan(ctx, o)
	if err != nil {
		return 2, err
	}
	var units []unit
	for _, one := range work {
		units = append(units, one.units...)
	}
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return 2, err
	}
	m, err := newMachine(o, stubs)
	if err != nil {
		return 2, err
	}
	defer func() { err = errors.Join(err, removeAll(m.work)) }()
	r := report{options: o, self: itself(m.self), work: work, units: units, outcomes: make([]outcome, len(units)), entries: entries, injected: stubs.Injections[o.inject] != nil}
	if err := r.begin(); err != nil {
		return 2, err
	}
	stopped := m.all(ctx, r, stderr)
	code, err = r.write(stdout)
	if err = errors.Join(stopped, err); err != nil { // what did finish is in the report all the same
		return 2, err
	}
	return code, nil
}

// all runs the comparisons and gives the report their outcomes. A worker that cannot start leaves them to the others.
func (m *machine) all(ctx context.Context, r report, stderr io.Writer) error {
	units := r.units
	workers := min(m.o.jobs, len(units))
	var writing sync.Mutex
	failures := make([]error, workers+1)
	var next, done, moved atomic.Int64
	var group sync.WaitGroup
	for number := range workers {
		group.Go(func() {
			place, err := m.slot(number)
			if err != nil {
				failures[number] = err
				return
			}
			for at := int(next.Add(1)) - 1; at < len(units) && ctx.Err() == nil; at = int(next.Add(1)) - 1 {
				got := place.compare(ctx, units[at], r.entries)
				if got.err != "" && ctx.Err() != nil {
					if got.left {
						writing.Lock()
						r.outcomes[at].behind = got.err
						writing.Unlock()
						failures[number] = fmt.Errorf("%s: %s", units[at], got.err)
					}
					return
				}
				got.done = true
				writing.Lock()
				r.outcomes[at] = got
				failures[workers] = errors.Join(failures[workers], r.append(at))
				writing.Unlock()
				_, _ = fmt.Fprintf(stderr, "[%d/%d] %s\n", done.Add(1), len(units), units[at])
				if !got.left {
					continue
				}
				// A process left alone still has the paths of this slot, also when they are deleted: the next side is elsewhere.
				_ = removeAll(place.folder) // else at the end
				if place, err = m.slot(workers + int(moved.Add(1)) - 1); err != nil {
					failures[number] = err
					return
				}
			}
		})
	}
	group.Wait()
	return errors.Join(append(failures, ctx.Err())...)
}

func (u unit) String() string {
	return fmt.Sprintf("%s #%d %.12s %s", u.repo.name, u.pull, u.head, u.mode.name)
}

func (s *slot) compare(ctx context.Context, u unit, entries []entry) outcome {
	failed := func(err error) outcome {
		text := strings.ReplaceAll(err.Error(), s.folder, "<work>")
		var left leftBehind
		return outcome{checks: []string{wholeRun}, left: errors.As(err, &left), err: strings.Join(strings.Fields(text), " ")}
	}
	server, err := startServer(u.repo.slug, u.known)
	if err != nil {
		return failed(err)
	}
	defer server.close()
	before, err := s.side(ctx, u, []string{s.real["python3"], filepath.Join(s.gates(), oldProgram)}, server)
	if err != nil {
		result := failed(fmt.Errorf("old side: %w", err))
		result.hit = before.hit
		return result
	}
	after, err := s.side(ctx, u, []string{s.o.newBin, "check"}, server)
	if err != nil {
		result := failed(fmt.Errorf("new side: %w", err))
		result.hit = before.hit || after.hit
		return result
	}
	if before.line == "" && after.line == "" { // two runs that both did nothing are no proof of anything
		return failed(fmt.Errorf("neither side gave a result: exit %d and %d, %q and %q; stderr %q and %q",
			before.exit, after.exit, before.verdict, after.verdict, before.stderr, after.stderr))
	}
	compared := compare(before, after)
	result := outcome{hit: before.hit || after.hit, checks: compared.checks, stderr: [2]string{before.stderr, after.stderr}}
	for _, one := range compared.found {
		result.found = append(result.found, judge(one, u.mode.name, entries))
	}
	return result
}
