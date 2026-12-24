// Provides the CI Scope command entry point.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/hook"
	checkrun "github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/run"
)

var installMarker = "ci-scope-managed-hook"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	core.CommandContext = ctx
	code := run(os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(args []string, out, errOut *os.File) int {
	if os.Getenv("CI_SCOPE_INSTALL_CHECK") == "1" {
		_, _ = fmt.Fprintln(out, installMarker)
		return 0
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, _ = fmt.Fprintln(out, "usage: ci-scope {check|status|wait|rerun|cancel|doctor|hook} [flags]")
		return 0
	}
	if len(args) > 0 && args[0] == "hook" {
		return hook.RunHook(args[1:], os.Stdin, out, errOut)
	}
	if len(args) > 0 && args[0] == "check" {
		return checkrun.Main(args[1:], os.Stdin, out, errOut)
	}
	return runCommand(args, out, errOut)
}
