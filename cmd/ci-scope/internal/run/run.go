// Package run owns `ci-scope check`: its flags and settings, the order of a run and its exit code.
package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/hold"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/server"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

// program is what a run gets from outside.
type program struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	activity       io.Writer // see command.Listener
	gates          gate.Registry
	copy           string // the folder of the pinned gates copy, for the gates that are still Python
	hold           func(ctx context.Context, check string, index int) (reason string, held time.Duration)
	timings        *timings.Recorder                                                          // of this run
	save           func(r *timings.Recorder, this timings.Run, entries []timings.Entry) error // nil: a run leaves no file
	totals         *teststep.Totals                                                           // nil: no test count is remembered
	keep           func(this kept) error                                                      // nil: no output is kept
	reading        func(ctx context.Context) *machine.Log                                     // starts the readings of the Mac; nil: there are none
}

// Main runs `ci-scope check` and returns its exit code: 0 passed, 1 a blocking result or none, 2 an error.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return wired(stdin, stdout, stderr).main(core.CommandContext, args)
}

// wired is the program with everything it has on this machine.
func wired(stdin io.Reader, stdout, stderr io.Writer) program {
	home, _ := os.UserHomeDir() // allow-no-ignored-error: without it the path below is relative, and a run refuses that
	return program{
		stdin: stdin, stdout: stdout, stderr: stderr, activity: command.Listener(),
		gates: gates, copy: filepath.Join(home, ".ci-scope", "gates"), hold: hold.Wait,
		save: (*timings.Recorder).Save, totals: &teststep.Totals{}, keep: kept.write, reading: reading,
	}
}

func (p program) main(ctx context.Context, args []string) int {
	opts, err := parse(args)
	if err != nil {
		_, _ = fmt.Fprintf(p.stderr, "%sci-scope check: error: %s\n", usage, err)
		return 2
	}
	if opts.Help {
		_, _ = fmt.Fprint(p.stdout, usage+help)
		return 0
	}
	p.timings = timings.New(time.Now)
	if err := p.refuse(opts); err != nil {
		return p.failed(err, false)
	}
	client, err := server.Load()
	if err != nil {
		return p.failed(err, opts.Hook)
	}
	client.Timings = p.timings
	if opts.Requests {
		text, err := ownerRequests(ctx, client, opts)
		_, _ = fmt.Fprint(p.stdout, text)
		if err != nil {
			return p.failed(err, opts.Hook)
		}
		return 0
	}
	found, err := p.run(ctx, client, opts)
	if err != nil {
		return p.failed(err, opts.Hook)
	}
	return p.finish(ctx, opts, found)
}

// finish prints the result, writes the local files and gives the exit code. The files can fail; the verdict and the code
// never depend on them.
func (p program) finish(ctx context.Context, opts Options, found report) int {
	entries, mac := p.timings.Finish(), found.mac.Report(ctx)
	verdict, code := result.VerdictLine(found.results), result.ExitCode(found.results, opts.Hook)
	verdict = p.withMac(verdict, opts.Event, found.results, mac)
	_, _ = fmt.Fprintln(p.stdout, verdict)
	if opts.JSON {
		line := result.JSONLine(found.results, found.configVersion)
		if measured, err := timings.JSON(entries); err == nil {
			line = strings.TrimSuffix(line, "}") + `, "timings": ` + measured + "}"
		}
		if readings, err := mac.JSON(); err == nil && mac != nil {
			line = strings.TrimSuffix(line, "}") + `, "machine": ` + readings + "}"
		}
		_, _ = fmt.Fprintln(p.stdout, line)
	}
	if opts.Event == gate.Local && p.save != nil { // the agent sends its timings to the server
		state, _, _ := strings.Cut(strings.TrimPrefix(verdict, "CI Scope: "), " ")
		run := timings.Run{Repository: found.repository, Tier: opts.Tier, Exit: code, State: state}
		p.notSaved("timings", p.save(p.timings, run, entries))
	}
	if opts.Event == gate.PullRequest && p.keep != nil { // it stays on this machine
		p.notSaved("output", p.keep(kept{found.repository, opts.Head, p.timings.Started(), found.outputs.text(found.results)}))
	}
	p.notSaved("test total", p.totals.Err())
	return code
}

// notSaved tells in one line why a local file was not written; nothing else depends on it.
func (p program) notSaved(what string, err error) {
	if err != nil {
		_, _ = fmt.Fprintf(p.stderr, "CI Scope: %s not saved: %s\n", what, result.Clip(err.Error(), 300))
	}
}

// refuse is what is wrong with a command line that argparse accepts.
func (p program) refuse(opts Options) error {
	if opts.StartOnStdin && opts.Repository == "" { // the first request would have to wait for the checkout
		return errors.New("--start-on-stdin needs --repository")
	}
	if opts.Requests {
		return nil
	}
	if opts.Event == gate.PullRequest && (opts.Base == "" || opts.Head == "") {
		return errors.New("--event pull_request needs --base and --head")
	}
	return nil
}

// failed reports a run without a result. A git hook lets the commit through when the repository is not registered or the
// server is down: the pull request check still applies.
func (p program) failed(err error, hook bool) int {
	var known *server.Error
	if hook && errors.As(err, &known) {
		switch known.Kind {
		case server.NotRegistered:
			return 0
		case server.Unavailable:
			_, _ = fmt.Fprintf(p.stderr, "CI Scope: skipped locally — %s; the pull request check still applies\n", err)
			return 0
		}
	}
	_, _ = fmt.Fprintf(p.stdout, "CI Scope: FAILED — %s\n", err)
	return 2
}
