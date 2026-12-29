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
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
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
}

func main() {
	ctx, cancel := context.WithCancel(withSignals(context.Background()))
	endWithGoRun(cancel)
	code := execute(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

// withSignals is cancelled by the signals that end a program. They stay handled until the process exits: a second one
// must not end it while the file is being put back. SIGHUP and SIGINT stay ignored if they were, as nohup wants;
// Go reports no other signal as ignored.
func withSignals(ctx context.Context) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	received := make(chan os.Signal, 1)
	for _, one := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		if !signal.Ignored(one) {
			signal.Notify(received, one)
		}
	}
	go func() {
		<-received
		cancel()
	}()
	return ctx
}

// endWithGoRun cancels the run when the go run that started it is gone: go run does not pass a SIGTERM on, and the
// tool would go on changing files unseen. Any other parent may end first, as a shell does with nohup.
func endWithGoRun(cancel func()) {
	parent := os.Getppid()
	name, err := exec.Command("ps", "-o", "comm=", "-p", fmt.Sprint(parent)).Output()
	if err != nil || filepath.Base(strings.TrimSpace(string(name))) != "go" {
		return
	}
	go func() {
		for os.Getppid() == parent {
			time.Sleep(200 * time.Millisecond)
		}
		cancel()
	}()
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
