// The command line of `ci-scope gate test-protection`.
package testprotection

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

const askHint = "No owner request exists for these edits yet. To create one for exactly this content, commit with " +
	"CI_SCOPE_TEST_EDIT_REASON='why the tests change' (the CI Scope git hook sends it); the owner then approves " +
	"it in the Inbox."

type options struct{ root, gitMode, base, head, config, approved, configApproved, requestOut string }

func parse(args []string, stderr io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("ci-scope gate test-protection", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.root, "root", "", "the project (required)")
	mode := flags.String("mode", "new", "new or all; accepted for symmetry with the other gates")
	flags.StringVar(&opts.gitMode, "git-mode", gate.Worktree, "worktree or committed")
	flags.StringVar(&opts.base, "base", "", "base commit (HEAD~1 for committed); the working tree is compared with it and with HEAD")
	flags.StringVar(&opts.head, "head", "HEAD", "head commit")
	flags.StringVar(&opts.config, "config", "", "JSON with patterns and exclude")
	flags.StringVar(&opts.approved, "approved", "", "JSON of the owner's approved test edits (path, fingerprint)")
	flags.StringVar(&opts.configApproved, "config-approved", "", "JSON of the owner's approved protected files")
	flags.StringVar(&opts.requestOut, "request-out", "", "write the unapproved test edits here as request items")
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	switch {
	case opts.root == "":
		return opts, errors.New("--root is required")
	case flags.NArg() > 0:
		return opts, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	case *mode != "new" && *mode != "all":
		return opts, fmt.Errorf("--mode is new or all, not %q", *mode)
	case opts.gitMode != gate.Worktree && opts.gitMode != gate.Committed:
		return opts, fmt.Errorf("--git-mode is worktree or committed, not %q", opts.gitMode)
	}
	return opts, nil
}

// Main is `ci-scope gate test-protection`: 0 without findings, 1 with some, 2 when it could not look.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	var findings []Finding
	var requests []Item
	if err == nil {
		findings, requests, err = opts.scan(ctx)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "test-protection: %v\n", err)
		return 2
	}
	for _, found := range findings {
		_, _ = fmt.Fprintf(stdout, "%s  %s  %s  %s\n", found.Path, found.Severity, found.Rule, found.Message)
	}
	if len(requests) > 0 && opts.requestOut == "" {
		_, _ = fmt.Fprintln(stdout, askHint)
	}
	return min(len(findings), 1)
}

func (o options) scan(ctx context.Context) ([]Finding, []Item, error) {
	scan := Scan{Changes: gitfiles.Changes{Committed: o.gitMode == gate.Committed, Base: o.base, Head: o.head}}
	if scan.Changes.Committed && o.base == "" {
		scan.Changes.Base = "HEAD~1"
	}
	top, err := gitfiles.Git(ctx, o.root, "rev-parse", "--show-toplevel") // git names every changed file from there
	if err != nil {
		return nil, nil, err
	}
	scan.Root = strings.TrimSuffix(top, "\n")
	if scan.Approved, err = loadApprovals(o.approved); err != nil {
		return nil, nil, err
	}
	if scan.ConfigApproved, err = loadApprovals(o.configApproved); err != nil {
		return nil, nil, err
	}
	if scan.Config, err = loadConfig(o.config); err != nil {
		return nil, nil, err
	}
	findings, requests, err := scan.Run(ctx)
	if err != nil || o.requestOut == "" {
		return findings, requests, err
	}
	raw, err := json.Marshal(append([]Item{}, requests...)) // [] and not null when there is nothing to ask
	if err == nil {
		err = os.WriteFile(o.requestOut, raw, 0o600)
	}
	return findings, requests, err
}

// resolve is the absolute path without links; the part that does not exist stays as it is written.
func resolve(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if !errors.Is(err, os.ErrNotExist) {
		return resolved, err
	}
	parent, err := resolve(filepath.Dir(absolute))
	return filepath.Join(parent, filepath.Base(absolute)), err
}
