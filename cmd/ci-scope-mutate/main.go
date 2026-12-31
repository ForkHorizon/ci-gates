// Command ci-scope-mutate measures how many deliberate breakages the tests of one Go package notice.
//
// It changes one place at a time in the package's non-test files, in the four ways AI_Analyze's mutate.py changes
// Python, runs the tests of the package and the packages under it, and puts the file back. A survivor is a change
// no test noticed; it can also be an equivalent mutant (same behaviour), so read the survivors before judging.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

const (
	exitError       = 1
	exitUsage       = 2
	exitInterrupted = 130
)

type options struct {
	pkg, out string
	count    int
	seed     uint64
	// fullPriority runs the tests at the priority of this process.
	fullPriority bool
}

func main() {
	ctx, cancel := context.WithCancel(withSignals(context.Background()))
	endWithGoRun(cancel)
	code := execute(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

func execute(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "ci-scope-mutate:", err)
		return exitUsage
	}
	if opts.fullPriority {
		background = nil
	}
	total, err := measure(ctx, opts, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "ci-scope-mutate:", err)
		if ctx.Err() != nil {
			return exitInterrupted
		}
		return exitError
	}
	_, _ = fmt.Fprintln(stdout, total.summary(opts.pkg))
	return 0
}

func parse(args []string, stderr io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("ci-scope-mutate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.pkg, "pkg", "", "folder of the Go package to change")
	flags.StringVar(&opts.out, "out", "", "new file for one JSON line per mutant")
	flags.IntVar(&opts.count, "count", 120, "how many places to change, all when there are fewer")
	flags.Uint64Var(&opts.seed, "seed", 7, "seed of the random sample")
	flags.BoolVar(&opts.fullPriority, "full-priority", false, "run go test at normal priority, not behind everything else on this Mac")
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	switch {
	case flags.NArg() > 0:
		return opts, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	case opts.pkg == "" || opts.out == "":
		return opts, errors.New("--pkg and --out are required")
	case opts.count < 1:
		return opts, errors.New("--count must be at least 1")
	}
	return opts, nil
}
