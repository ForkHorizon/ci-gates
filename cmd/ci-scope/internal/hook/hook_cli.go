// Parses ci-scope hook {stop|pushed} [--agent claude|codex] [--record-only] and reads the hook JSON on stdin.
package hook

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

const hookUsage = "usage: ci-scope hook {stop|pushed} [--agent claude|codex] [--record-only]"

// runHook exits 0 on malformed input: a broken hook must never trap an agent. Usage errors exit 1, which both
// clients show without blocking.
func RunHook(args []string, stdin io.Reader, out, errOut io.Writer) int {
	if len(args) == 0 || args[0] != "stop" && args[0] != "pushed" {
		_, _ = fmt.Fprintln(errOut, hookUsage)
		return 1
	}
	flags := flag.NewFlagSet("ci-scope hook "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	client := flags.String("agent", "claude", "claude or codex")
	recordOnly := flags.Bool("record-only", false, "record the push without waiting")
	if err := flags.Parse(args[1:]); err != nil || len(flags.Args()) != 0 || !hookClients[*client] || args[0] == "stop" && *recordOnly {
		_, _ = fmt.Fprintln(errOut, hookUsage)
		return 1
	}
	if !filepath.IsAbs(core.HomeDir()) { // no home folder: the hooks' files would land in the current directory
		return 0
	}
	started := time.Now()
	raw, ok := readHookInput(stdin, 2*time.Second)
	if !ok {
		return 0
	}
	input, ok := parseHookInput(raw)
	if !ok {
		return 0
	}
	if args[0] == "stop" {
		// Server and git end with the judging budget, counted from the start (a slow stdin uses it up); the file
		// write follows.
		ctx, cancel := context.WithDeadline(core.CommandContext, started.Add(stopBudget))
		defer cancel()
		return runHookStop(input, liveHookEnv(ctx), out)
	}
	ctx, cancel := context.WithTimeout(core.CommandContext, waiterLimit+2*time.Minute)
	defer cancel()
	return runHookPushed(*client, *recordOnly, input, liveHookEnv(ctx), errOut)
}

// readHookInput reads at most 4 MB of stdin, and gives up when stdin is not closed in time.
func readHookInput(stdin io.Reader, wait time.Duration) ([]byte, bool) {
	done := make(chan []byte, 1)
	go func() {
		raw, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
		if err != nil {
			raw = nil
		}
		done <- raw
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case raw := <-done:
		return raw, raw != nil
	case <-timer.C:
		return nil, false
	}
}
