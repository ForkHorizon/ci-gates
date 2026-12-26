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
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/server"
)

// program is what a run gets from outside.
type program struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	activity       io.Writer // see command.Listener
	gates          gate.Registry
	copy           string // the folder of the pinned gates copy, for the gates that are still Python
	hold           func(ctx context.Context, check string, index int) (reason string, held time.Duration)
}

// Main runs `ci-scope check` and returns its exit code: 0 passed, 1 a blocking result or none, 2 an error.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	home, _ := os.UserHomeDir() // allow-no-ignored-error: without it the path below is relative, and a run refuses that
	return program{
		stdin: stdin, stdout: stdout, stderr: stderr, activity: command.Listener(),
		gates: gates, copy: filepath.Join(home, ".ci-scope", "gates"), hold: hold.Wait,
	}.main(core.CommandContext, args)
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
	if err := p.refuse(opts); err != nil {
		return p.failed(err, false)
	}
	client, err := server.Load()
	if err != nil {
		return p.failed(err, opts.Hook)
	}
	if opts.Requests {
		text, err := ownerRequests(ctx, client, opts)
		if err != nil {
			return p.failed(err, opts.Hook)
		}
		_, _ = fmt.Fprint(p.stdout, text)
		return 0
	}
	results, version, err := p.run(ctx, client, opts)
	if err != nil {
		return p.failed(err, opts.Hook)
	}
	_, _ = fmt.Fprintln(p.stdout, result.VerdictLine(results))
	if opts.JSON {
		_, _ = fmt.Fprintln(p.stdout, result.JSONLine(results, version))
	}
	return result.ExitCode(results, opts.Hook)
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
	var missing []string
	for _, id := range []string{protectedFiles, "test-protection"} { // until tasks 260 and 261
		if !p.gates.Has(id) {
			missing = append(missing, id)
		}
	}
	if missing != nil {
		return errors.New("the Go run path is not complete yet: " + strings.Join(missing, ", "))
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
