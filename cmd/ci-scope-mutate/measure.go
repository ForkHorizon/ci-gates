// The measurement: put a mutant in place, run the tests, put the file back, write the result.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	slower    = 10               // a mutant's tests may take this many times the unmutated ones of their package
	shortest  = 10 * time.Second // but never less: on a busy machine a short run varies more than that
	namesKept = 40               // as in mutate.py: killed_by has the full number
)

// tester runs the tests on the files as they are now, with work as the folder for go's temporary files.
type tester func(ctx context.Context, work string) (outcome, error)

// campaign is what stays the same for all mutants of a run.
type campaign struct {
	kept          vault
	test          tester
	out, progress io.Writer
}

// measure runs the whole measurement of one package.
func measure(ctx context.Context, opts options, progress io.Writer) (totals, error) {
	dir, opened, unlock, err := open(ctx, opts.pkg, progress)
	if err != nil {
		return totals{}, err
	}
	defer unlock()
	empty, err := checkOut(opts.out, dir)
	if err != nil {
		return totals{}, err
	}
	sites, err := findSites(opened.files, opened.packages)
	if err != nil {
		return totals{}, err
	}
	if len(sites) == 0 {
		return totals{}, errors.New("nothing to change in " + opts.pkg)
	}
	if err := opened.kept.begin(); err != nil {
		return totals{}, err
	}
	defer func() { // the marker stays while a file is not the original: restore has said so, the next run does too
		if err := opened.kept.check(io.Discard); err != nil {
			_, _ = fmt.Fprintln(progress, "ci-scope-mutate:", err)
		}
	}()
	base, err := goTest(ctx, dir, 0)
	if err == nil {
		err = green(base)
	}
	if err != nil {
		return totals{}, err
	}
	limit := limitFor(base.slowest)
	picked := sample(sites, opts.count, opts.seed)
	_, _ = fmt.Fprintf(progress, "%d of %d sites in %d files; %d tests pass, limit %s\n",
		len(picked), len(sites), len(opened.files), base.passed, limit.Round(time.Second))
	test := func(ctx context.Context, work string) (outcome, error) {
		found, err := runTests(ctx, dir, work, limit)
		return found.against(base), err
	}
	out, err := createOut(opts.out, empty)
	if err != nil {
		return totals{}, err
	}
	total, err := campaign{opened.kept, test, out, progress}.run(ctx, picked)
	return total, errors.Join(err, out.Close())
}

// limitFor is how long a mutant's tests may take in one package, from the slowest package of the unmutated run.
func limitFor(slowest time.Duration) time.Duration { return max(shortest, slower*slowest) }

func green(base outcome) error {
	switch {
	case base.notCompiled:
		return errors.New("the unmutated tests do not compile")
	case len(base.failed) > 0:
		return fmt.Errorf("the unmutated tests fail: %s", strings.Join(base.failed[:min(5, len(base.failed))], ", "))
	case base.passed == 0:
		return errors.New("no test ran on the unmutated package")
	}
	return nil
}

// run tries each site and writes a line for each mutant that compiles.
func (c campaign) run(ctx context.Context, sites []site) (totals, error) {
	var total totals
	lines := json.NewEncoder(c.out)
	lines.SetEscapeHTML(false)
	for _, place := range sites {
		started := time.Now()
		found, err := c.try(ctx, place)
		if err != nil {
			return total, err
		}
		verdict := "SURVIVED"
		switch {
		case found.notCompiled:
			total.notCompiled++
			_, _ = fmt.Fprintf(c.progress, "DROPPED  %s:%d %s (does not compile)\n", place.file.name, place.line, place.kind)
			continue
		case len(found.failed) > 0:
			total.killed++
			verdict = "KILLED  "
		}
		total.valid++
		seconds := float64(time.Since(started).Milliseconds()/100) / 10
		names := append([]string{}, found.failed[:min(namesKept, len(found.failed))]...)
		if err := lines.Encode(row{place.file.name, place.line, place.kind, place.before(), place.after(),
			len(found.failed), names, seconds}); err != nil {
			return total, err
		}
		_, _ = fmt.Fprintf(c.progress, "%s %s:%d %s (%d tests, %.1fs)\n",
			verdict, place.file.name, place.line, place.kind, len(found.failed), seconds)
	}
	return total, nil
}

// afterKeep is where a test edits the file.
var afterKeep = func() {}

func unedited(file *source) error {
	now, err := os.ReadFile(file.path)
	if err != nil || string(now) != file.text {
		return errors.Join(fmt.Errorf("%s changed during the run", file.path), err)
	}
	return nil
}

// try runs the tests with one mutant in place. The file is put back however the tests end, a panic included.
func (c campaign) try(ctx context.Context, place site) (found outcome, err error) {
	if err := ctx.Err(); err != nil {
		return outcome{}, err
	}
	work, removeWork, err := workFolder()
	if err != nil {
		return outcome{}, err
	}
	defer removeWork() // runs after restore: removing can take long, and the mutant must not stay in the file meanwhile
	path, mutant, written := place.file.path, place.mutant(), false
	if err := unedited(place.file); err != nil {
		return outcome{}, err
	}
	if err := c.kept.keep(place.file); err != nil {
		return outcome{}, err
	}
	afterKeep()
	if err := unedited(place.file); err != nil { // saving takes a while; the file is somebody's edit now and stays
		return outcome{}, errors.Join(err, c.kept.forget())
	}
	defer func() {
		if failure := c.kept.restore(place.file, mutant, written, removeWork); failure != nil {
			err = errors.Join(err, failure)
		}
	}()
	if err := os.WriteFile(path, []byte(mutant), 0o644); err != nil {
		return outcome{}, err
	}
	written = true
	return c.test(ctx, work)
}

// against adds what only the comparison with the unmutated run shows: tests that did not run although nothing failed,
// because the mutant ended the test binary early. Only whole tests count: a mutant may well change how many subtests
// a test has, and no test noticed that.
func (o outcome) against(base outcome) outcome {
	if o.notCompiled || len(o.failed) > 0 {
		return o
	}
	for _, test := range base.ran {
		pkg, _, _ := strings.Cut(test, "::")
		if name := pkg + notRun; !slices.Contains(o.ran, test) && !slices.Contains(o.failed, name) {
			o.failed = append(o.failed, name)
		}
	}
	return o
}
