// Parses the public command line and dispatches commands.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func runCommand(args []string, out, errOut io.Writer) int {
	options, err := parseOptions(args, errOut)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		if hasJSONFlag(args) {
			return core.Output(out, core.Verdict{State: "ERROR", Detail: core.Redact(err.Error(), core.ConfiguredSecrets())}, nil, core.OutputView{JSON: true})
		}
		return core.Output(out, core.Verdict{State: "ERROR", Detail: core.Redact(err.Error(), core.ConfiguredSecrets())}, nil, core.OutputView{})
	}
	if options.Command == "wait" {
		options.WaitStarted = time.Now()
		ctx, cancel := context.WithDeadline(core.CommandContext, options.WaitStarted.Add(time.Duration(options.Timeout*float64(time.Second))))
		previous := core.CommandContext
		core.CommandContext = ctx
		defer func() { cancel(); core.CommandContext = previous }()
	}
	return execute(options, out, errOut)
}

func parseOptions(args []string, errOut io.Writer) (core.Options, error) {
	if len(args) == 0 {
		return core.Options{}, fmt.Errorf("usage: ci-scope {check|status|wait|rerun|cancel|doctor} [flags]")
	}
	command := args[0]
	switch command {
	case "status", "wait", "rerun", "cancel", "doctor":
	default:
		return core.Options{}, fmt.Errorf("unknown command %q (see ci-scope --help)", command)
	}
	flags := flag.NewFlagSet("ci-scope "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	result := core.Options{Command: command, Timeout: 540}
	flags.StringVar(&result.Root, "root", "", "local repository checkout")
	flags.StringVar(&result.Repository, "repository", "", "owner/name")
	flags.StringVar(&result.Head, "head", "", "full commit sha")
	flags.BoolVar(&result.JSON, "json", false, "print one JSON object")
	if command == "wait" {
		flags.Float64Var(&result.Timeout, "timeout", 540, "maximum wait in seconds")
	}
	if command == "doctor" {
		flags.BoolVar(&result.RestartAgent, "restart-agent", false, "restart an offline agent")
	}
	if err := flags.Parse(expandPrefixes(flags, args[1:])); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(errOut)
			flags.Usage()
			if command == "doctor" {
				_, _ = fmt.Fprintln(errOut, "Also reports processes that a killed test or check left running, with the command that stops each. It never stops one itself.")
			}
		}
		return core.Options{}, err
	}
	if len(flags.Args()) != 0 {
		return core.Options{}, fmt.Errorf("unexpected argument %q", flags.Args()[0])
	}
	if command == "wait" && (math.IsNaN(result.Timeout) || math.IsInf(result.Timeout, 0) || result.Timeout <= 0 || result.Timeout >= float64(math.MaxInt64)/float64(time.Second)) {
		return core.Options{}, fmt.Errorf("timeout must be a positive finite number of seconds")
	}
	return result, nil
}

// expandPrefixes turns a unique flag prefix into the full name, as argparse did for task 03's status.
func expandPrefixes(flags *flag.FlagSet, args []string) []string {
	expanded := append([]string{}, args...)
	for i, arg := range expanded {
		if arg == "--" {
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		// -h, --he, --hel stay help requests (argparse treated --he as ambiguous, never as --head).
		if !strings.HasPrefix(arg, "-") || name == "" || flags.Lookup(name) != nil || strings.HasPrefix("help", name) {
			continue
		}
		var matches []string
		flags.VisitAll(func(f *flag.Flag) {
			if strings.HasPrefix(f.Name, name) {
				matches = append(matches, f.Name)
			}
		})
		if len(matches) == 1 {
			expanded[i] = "--" + matches[0]
			if hasValue {
				expanded[i] += "=" + value
			}
		}
	}
	return expanded
}

func hasJSONFlag(args []string) bool {
	for _, arg := range args {
		name, value, hasValue := strings.Cut(strings.ToLower(strings.TrimLeft(arg, "-")), "=")
		if strings.HasPrefix(arg, "-") && name != "" && strings.HasPrefix("json", name) && (!hasValue || value == "true") {
			return true
		}
	}
	return false
}
