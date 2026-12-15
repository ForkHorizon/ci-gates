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
)

type options struct {
	command, root, repository, head string
	json, restartAgent              bool
	timeout                         float64
	waitStarted                     time.Time
}

func runCommand(args []string, out, errOut io.Writer) int {
	options, err := parseOptions(args, errOut)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		if hasJSONFlag(args) {
			return output(out, verdict{state: "ERROR", detail: redact(err.Error(), configuredSecrets())}, nil, outputView{json: true})
		}
		return output(out, verdict{state: "ERROR", detail: redact(err.Error(), configuredSecrets())}, nil, outputView{})
	}
	if options.command == "wait" {
		options.waitStarted = time.Now()
		ctx, cancel := context.WithDeadline(commandContext, options.waitStarted.Add(time.Duration(options.timeout*float64(time.Second))))
		previous := commandContext
		commandContext = ctx
		defer func() { cancel(); commandContext = previous }()
	}
	return execute(options, out, errOut)
}

func parseOptions(args []string, errOut io.Writer) (options, error) {
	if len(args) == 0 {
		return options{}, fmt.Errorf("usage: ci-scope {status|wait|rerun|cancel|doctor} [flags]")
	}
	command := args[0]
	switch command {
	case "status", "wait", "rerun", "cancel", "doctor":
	default:
		return options{}, fmt.Errorf("unknown command %q (see ci-scope --help)", command)
	}
	flags := flag.NewFlagSet("ci-scope "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	result := options{command: command, timeout: 540}
	flags.StringVar(&result.root, "root", "", "local repository checkout")
	flags.StringVar(&result.repository, "repository", "", "owner/name")
	flags.StringVar(&result.head, "head", "", "full commit sha")
	flags.BoolVar(&result.json, "json", false, "print one JSON object")
	if command == "wait" {
		flags.Float64Var(&result.timeout, "timeout", 540, "maximum wait in seconds")
	}
	if command == "doctor" {
		flags.BoolVar(&result.restartAgent, "restart-agent", false, "restart an offline agent")
	}
	if err := flags.Parse(expandPrefixes(flags, args[1:])); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(errOut)
			flags.Usage()
		}
		return options{}, err
	}
	if len(flags.Args()) != 0 {
		return options{}, fmt.Errorf("unexpected argument %q", flags.Args()[0])
	}
	if command == "wait" && (math.IsNaN(result.timeout) || math.IsInf(result.timeout, 0) || result.timeout <= 0 || result.timeout >= float64(math.MaxInt64)/float64(time.Second)) {
		return options{}, fmt.Errorf("timeout must be a positive finite number of seconds")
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
