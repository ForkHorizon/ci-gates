// The command `ci-scope upgrade`: its flags, the upgrade and the rollback.
package upgrade

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

const (
	usage = `usage: ci-scope upgrade [--gates DIR]
       ci-scope upgrade --rollback

Builds the commit that is checked out in the ci-gates copy DIR (default ~/.ci-scope/gates) into ~/.ci-scope/bin/<commit>/
and makes the git hooks use it. --rollback puts the previous hook files back; a second --rollback undoes the first.
When the installed ci-scope is broken, run any ~/.ci-scope/bin/<commit>/ci-scope upgrade --rollback.
`
	agentPlist    = "Library/LaunchAgents/com.forkhorizon.ci-scope.agent.plist"
	goWrapperCall = ` check "$@"`
	// A missing ci-scope refuses the commit, and a shell's own message would not say what to do about it.
	goWrapper = "#!/bin/sh\n# " + marker + "\ncli=%s\n" + `if [ ! -x "$cli" ]; then
  echo "CI Scope: the check cannot run, $cli is missing or broken. To repair (needs Go): cd ~/.ci-scope/gates && go run ./cmd/ci-scope upgrade" >&2
  exit 126
fi
exec "$cli"` + goWrapperCall + "\n"
)

// Main runs the command and returns its exit code: 0, or 2 when it refused or failed.
func Main(ctx context.Context, args []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("ci-scope upgrade", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	gates := flags.String("gates", "", "")
	back := flags.Bool("rollback", false, "")
	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		_, _ = fmt.Fprint(out, usage)
		return 0
	case err == nil && flags.NArg() > 0:
		err = fmt.Errorf("unexpected argument %q", flags.Arg(0))
	case err == nil && *back && *gates != "":
		err = errors.New("--gates does not go with --rollback")
	}
	message := ""
	if err == nil {
		message, err = start(ctx, *gates, *back)
	}
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "ci-scope upgrade: %v\n", err)
		return 2
	}
	_, _ = fmt.Fprintln(out, "CI Scope: "+message)
	return 0
}

// start finds the folders, takes the lock and refuses foreign files; only then anything is changed.
func start(ctx context.Context, gates string, back bool) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if gates == "" {
		gates = filepath.Join(home, ".ci-scope/gates")
	}
	if gates, err = filepath.Abs(gates); err != nil {
		return "", err
	}
	hooks, err := gitfiles.Git(ctx, home, "config", "--global", "--type=path", "--default", "", "--get", "core.hooksPath")
	if err != nil {
		return "", fmt.Errorf("cannot read core.hooksPath: %w", err)
	}
	if hooks = strings.TrimSuffix(hooks, "\n"); hooks == "" {
		return "", fmt.Errorf("core.hooksPath is not set: run python3 %s first", core.ShellQuote(filepath.Join(gates, "scripts/install_hooks.py")))
	}
	if !filepath.IsAbs(hooks) {
		return "", fmt.Errorf("core.hooksPath is %s, which is another folder in every repository", hooks)
	}
	s := store{bin: filepath.Join(home, ".ci-scope/bin"), hooks: filepath.Clean(hooks)}
	if err := refuseForeign(s.hooks, s.bin); err != nil {
		return "", err
	}
	lock, err := s.lock()
	if lock != nil {
		defer func() { _ = lock.Close() }()
	}
	if err != nil {
		return "", err
	}
	if back {
		return s.rollback()
	}
	return s.upgrade(ctx, gates, filepath.Join(home, agentPlist))
}

func (s store) upgrade(ctx context.Context, gates, plist string) (string, error) {
	sha, err := headOf(ctx, gates)
	if err != nil {
		return "", err
	}
	script, err := os.ReadFile(filepath.Join(gates, "scripts/hooks/ci-scope-hook"))
	if err != nil {
		return "", err
	}
	if err := s.build(ctx, gates, sha); err != nil {
		return "", err
	}
	if err := sameCommit(ctx, gates, sha); err != nil { // the hook script is from the copy too
		return "", err
	}
	warning, err := s.linkPython(ctx, filepath.Dir(s.binary(sha)))
	if err != nil {
		return "", err
	}
	wrapper := fmt.Sprintf(goWrapper, core.ShellQuote(filepath.Join(s.hooks, "ci-scope")))
	target := hookSet{
		"ci-scope":       {link: s.binary(sha)},
		"ci-scope-check": {data: []byte(wrapper), mode: 0o755},
		"pre-commit":     {data: script, mode: 0o755},
		"pre-push":       {data: script, mode: 0o755},
	}
	if !target.checks(s.hooks) {
		return "", fmt.Errorf("the hooks of %s would run no check", gates)
	}
	if err := refuseForeign(s.hooks, s.bin); err != nil { // the build took a while
		return "", err
	}
	current, _, err := s.settle()
	if err != nil {
		return "", err
	}
	message := "hooks are already at " + sha[:7]
	if !current.equal(target) { // else the set for a rollback would become the one in use
		if err := s.switchTo(target, current, upgradeJournal); err != nil {
			return "", err
		}
		message = "upgraded hooks to " + sha[:7] + " (rollback: ci-scope upgrade --rollback)"
	}
	if err := s.prune(plist); err != nil {
		message += "\nold versions were not removed: " + err.Error()
	}
	return message + warning, nil
}

func (s store) rollback() (string, error) {
	current, done, err := s.settle()
	if err != nil || done != "" {
		return done, err
	}
	saved, err := readSet(filepath.Join(s.bin, rollbackFolder))
	if err != nil {
		return "", err
	}
	if len(saved) == 0 {
		return "", errors.New("there is nothing to roll back to")
	}
	if saved.equal(current) {
		return "", errors.New("there is nothing to roll back to: the saved hooks are the ones that are installed")
	}
	if !saved.checks(s.hooks) {
		return "", fmt.Errorf("the hooks in %s would run no check; not putting them back", filepath.Join(s.bin, rollbackFolder))
	}
	if err := s.switchTo(saved, current, rollbackJournal); err != nil {
		return "", err
	}
	return "put the previous hooks back (again: ci-scope upgrade --rollback)", nil
}
