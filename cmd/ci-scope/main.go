// Provides the CI Scope command entry point.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/testprotection"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/hook"
	checkrun "github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/run"
)

var installMarker = "ci-scope-managed-hook"

func main() {
	signals := []os.Signal{os.Interrupt}
	if len(os.Args) > 1 && os.Args[1] == "gate" { // a stopped check still removes its temporary folder
		signals = append(signals, syscall.SIGTERM)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	core.CommandContext = ctx
	code := run(os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(args []string, out, errOut *os.File) int {
	if len(args) > 1 && args[0] == "gate" { // for the Python run path, until it is gone; before anything the environment decides
		switch args[1] {
		case "test-protection":
			return testprotection.Main(core.CommandContext, args[2:], out, errOut)
		case "test-guard":
			return testprotection.GuardMain(core.CommandContext, args[2:], os.Stdin, errOut)
		}
	}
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
