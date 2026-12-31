// What the result of a run says of the Mac it ran on.
package run

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// reading starts the readings of a run on this Mac.
func reading(ctx context.Context) *machine.Log { return machine.NewLog(ctx, machine.Read) }

// cleaner puts the checkout back to its commit before the second run of a test step; nil, so that no step runs twice, unless
// the caller says that nobody works in the checkout. It is made before the first command
// starts. The folder is the one that the caller named: project.root is git's answer, which may be a folder above it or,
// with git's variables set, any other.
func cleaner(ctx context.Context, opts Options, project checkout) func(ctx context.Context) error {
	if os.Getenv(command.Disposable) != "1" {
		return nil
	}
	disposable, err := gitfiles.NewDisposable(ctx, opts.Root, project.root, opts.Head)
	if err != nil {
		return func(context.Context) error { return err }
	}
	return disposable.Clean
}

// withMac adds the readings to the verdict of a pull request run, whose first line is all that the agent sends to the
// server. For other runs they go to stderr, above the verdict.
func (p program) withMac(verdict, event string, results []result.Result, mac *machine.Report) string {
	if mac == nil {
		return verdict
	}
	if event != gate.PullRequest {
		for _, line := range mac.Lines() {
			_, _ = fmt.Fprintln(p.stderr, line)
		}
		return verdict
	}
	var failed []string
	for _, item := range results {
		if item.Status != result.Passed {
			failed = append(failed, item.ID)
		}
	}
	return strings.Replace(verdict, " — ", " ("+mac.Note(failed)+") — ", 1)
}
