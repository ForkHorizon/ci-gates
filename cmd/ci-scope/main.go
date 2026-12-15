// Provides the CI Scope command entry point.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
)

var installMarker = "ci-scope-managed-hook"
var commandContext = context.Background()

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	commandContext = ctx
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
		_, _ = fmt.Fprintln(out, "usage: ci-scope {status|wait|rerun|cancel|doctor} [flags]")
		return 0
	}
	return runCommand(args, out, errOut)
}
