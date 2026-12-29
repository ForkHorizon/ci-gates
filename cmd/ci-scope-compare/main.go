// Command ci-scope-compare runs the Python and the Go run path on the same commits and lists every difference. It reads
// clones and fixtures that somebody prepared and asks nobody but the CI Scope server, and that only in `record`.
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
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const usage = `usage: ci-scope-compare record --repository OWNER/NAME --out DIR
       ci-scope-compare run --old-gates DIR --new-bin PATH --history DIR --clones DIR --fixtures DIR --out DIR
                            [--repo NAME]... [--limit N] [--commits last|all] [--jobs N] [--inject NAME]
                            [--pr N] [--commit SHA] [--mode MODE]... [--python PATH] [--timeout DURATION]
                            [--explained FILE] [--stubs FILE]
`

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "stub" || os.Args[1] == "hook") { // it ends by a signal as the tool it stands in for
		os.Exit(command(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
	}
	// SIGPIPE: with "| head" the output may be closed before the end.
	// The signals stay caught to the very end: one that comes after the cleaning must not take the exit code.
	ctx, _ := signal.NotifyContext(context.Background(), heeded(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)...)
	os.Exit(command(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// heeded leaves out the signals that whoever started this said to ignore, as nohup does with SIGHUP: asking for one would
// undo that. SIGTERM always stays, as an empty list would mean every signal.
func heeded(signals ...os.Signal) []os.Signal {
	return slices.DeleteFunc(signals, func(one os.Signal) bool { return one != syscall.SIGTERM && signal.Ignored(one) })
}

// command returns the exit code: 0 no unexplained difference, 1 some, 2 the comparison did not happen.
func command(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	name, rest := "", args
	if len(args) > 0 {
		name, rest = args[0], args[1:]
	}
	var err error
	code := 0
	switch name {
	case "stub": // what the stand-ins on PATH call
		return stub(rest, stdout, stderr)
	case "hook": // what git calls
		return runHook(rest, stderr)
	case "record":
		err = recordCommand(ctx, rest, stdout, stderr)
	case "run":
		code, err = runCommand(ctx, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci-scope-compare: %s\n", err)
		return 2
	}
	return code
}

// list is a flag that may be given more than once.
type list []string

func (l *list) String() string { return strings.Join(*l, ",") }

func (l *list) Set(value string) error {
	*l = append(*l, value)
	return nil
}

// options are the flags of `run`. Paths are absolute.
type options struct {
	oldGates, newBin, history, clones, fixtures, out string
	python, explained, stubs                         string
	repos, modes                                     list
	commits, commit, inject                          string
	pull, limit, jobs                                int
	timeout                                          time.Duration
}

func parseRun(args []string, stderr io.Writer) (options, error) {
	var o options
	flags := flag.NewFlagSet("ci-scope-compare run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&o.oldGates, "old-gates", "", "checkout of ci-gates whose Python run path is the old side")
	flags.StringVar(&o.newBin, "new-bin", "", "built ci-scope, the new side")
	flags.StringVar(&o.history, "history", "", "folder of <name>.jsonl, one pull request per line")
	flags.StringVar(&o.clones, "clones", "", "folder of <name>, clones with every pull request head fetched")
	flags.StringVar(&o.fixtures, "fixtures", "", "folder that `record` wrote")
	flags.StringVar(&o.out, "out", "", "folder for summary.md and differences.jsonl")
	flags.Var(&o.repos, "repo", "only this repository name (repeatable)")
	flags.Var(&o.modes, "mode", "only this mode (repeatable): "+strings.Join(modeNames(), ", "))
	flags.StringVar(&o.commits, "commits", "last", "last or all commits of a pull request")
	flags.IntVar(&o.pull, "pr", 0, "only this pull request")
	flags.StringVar(&o.commit, "commit", "", "only this head commit")
	flags.IntVar(&o.limit, "limit", 0, "at most N commits per repository")
	flags.IntVar(&o.jobs, "jobs", 1, "comparisons at the same time")
	flags.StringVar(&o.inject, "inject", "", "a fault from the stub rules, or a fixture variant: "+strings.Join(variantNames(), ", "))
	flags.StringVar(&o.python, "python", "python3", "interpreter of the old side")
	flags.DurationVar(&o.timeout, "timeout", 3*time.Hour, "limit of one side of one comparison")
	flags.StringVar(&o.explained, "explained", "", "explained differences instead of the built-in list")
	flags.StringVar(&o.stubs, "stubs", "", "stub rules instead of the built-in ones")
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	if flags.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return o, o.check()
}

func (o *options) check() error {
	for _, needed := range []struct {
		name string
		path *string
	}{
		{"--old-gates", &o.oldGates},
		{"--new-bin", &o.newBin},
		{"--history", &o.history},
		{"--clones", &o.clones},
		{"--fixtures", &o.fixtures},
		{"--out", &o.out},
	} {
		if *needed.path == "" {
			return fmt.Errorf("%s is required", needed.name)
		}
	}
	for _, path := range []*string{&o.oldGates, &o.newBin, &o.history, &o.clones, &o.fixtures, &o.out, &o.explained, &o.stubs} {
		if *path == "" {
			continue
		}
		absolute, err := filepath.Abs(*path)
		if err != nil {
			return err
		}
		*path = absolute
	}
	python, err := exec.LookPath(o.python)
	if err != nil {
		return fmt.Errorf("--python: %w", err)
	}
	if o.python, err = filepath.Abs(python); err != nil { // the reproduce command may run anywhere
		return err
	}
	for _, name := range o.modes {
		if !slices.Contains(modeNames(), name) {
			return fmt.Errorf("--mode is one of %s, not %q", strings.Join(modeNames(), ", "), name)
		}
	}
	if o.commits != "last" && o.commits != "all" {
		return fmt.Errorf("--commits is last or all, not %q", o.commits)
	}
	if o.jobs < 1 || o.jobs > 32 {
		return fmt.Errorf("--jobs is 1 to 32, not %d", o.jobs)
	}
	if o.limit < 0 {
		return fmt.Errorf("--limit is not negative, not %d", o.limit)
	}
	return nil
}

// reproduce is the command that repeats one comparison.
func (o options) reproduce(self []string, u unit) string {
	words := append(slices.Clone(self), "run",
		"--old-gates", o.oldGates, "--new-bin", o.newBin, "--history", o.history, "--clones", o.clones,
		"--fixtures", o.fixtures, "--repo", u.repo.name, "--pr", strconv.Itoa(u.pull), "--commit", u.head,
		"--mode", u.mode.name, "--python", o.python, "--timeout", o.timeout.String())
	for _, extra := range [][2]string{{"--inject", o.inject}, {"--explained", o.explained}, {"--stubs", o.stubs}} {
		if extra[1] != "" {
			words = append(words, extra[0], extra[1])
		}
	}
	words = append(words, "--out", filepath.Join(o.out, "reproduce"))
	for at, word := range words {
		words[at] = quote(word)
	}
	return strings.Join(words, " ")
}

// quote makes a word safe for a shell.
func quote(word string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./:=+-", r)
	}
	if word != "" && !strings.ContainsFunc(word, func(r rune) bool { return !plain(r) }) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
