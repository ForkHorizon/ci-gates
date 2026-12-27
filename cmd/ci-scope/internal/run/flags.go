// The flags of `ci-scope check`, read by the rules of Python's argparse: package flag also takes -tier for --tier,
// stops at the first positional argument and words its errors differently.
package run

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const usage = `usage: ci-scope check [-h] [--tier {commit,push}] [--root ROOT]
                      [--event {local,pull_request}] [--base BASE]
                      [--head HEAD] [--repository REPOSITORY]
                      [--config-version CONFIG_VERSION] [--hook] [--requests]
                      [--json] [--start-on-stdin]
`

const help = `
options:
  -h, --help            show this help message and exit
  --tier {commit,push}
  --root ROOT
  --event {local,pull_request}
  --base BASE           Base commit; required with --event pull_request.
  --head HEAD           Head commit; required with --event pull_request.
  --repository REPOSITORY
                        owner/name; defaults to the origin remote.
  --config-version CONFIG_VERSION
                        Use this past version of the server config (to repeat
                        an earlier run).
  --hook                Git hook mode: stay quiet for unregistered
                        repositories and do not block when the server is down.
  --requests            Print the status of the owner requests (protected
                        files, test edits) of the repository and exit.
  --json                Print the full result as JSON after the one-line
                        verdict.
  --start-on-stdin      Ask the server at once, but leave the root alone until
                        the line "go" arrives on stdin.
`

// Options is a parsed command line. ConfigVersion 0 means the current version.
type Options struct {
	Tier, Root, Event, Base, Head, Repository string
	ConfigVersion                             int
	Hook, Requests, JSON, Help                bool
	StartOnStdin                              bool
}

// option is one flag: exactly one of on, text and number is set.
type option struct {
	name    string
	on      *bool
	text    *string
	number  *int
	choices []string
	exact   bool // no prefix stands for it: Python does not have the flag, and its prefixes keep their meaning
}

func (o *Options) table() []option {
	return []option{
		{name: "-h", on: &o.Help},
		{name: "--help", on: &o.Help},
		{name: "--tier", text: &o.Tier, choices: []string{"commit", "push"}},
		{name: "--root", text: &o.Root},
		{name: "--event", text: &o.Event, choices: []string{"local", "pull_request"}},
		{name: "--base", text: &o.Base},
		{name: "--head", text: &o.Head},
		{name: "--repository", text: &o.Repository},
		{name: "--config-version", number: &o.ConfigVersion},
		{name: "--hook", on: &o.Hook},
		{name: "--requests", on: &o.Requests},
		{name: "--json", on: &o.JSON},
		{name: "--start-on-stdin", on: &o.StartOnStdin, exact: true},
	}
}

// set stores the value of a flag, or says what is wrong with it.
func (o option) set(value string) error {
	if o.choices != nil && !slices.Contains(o.choices, value) {
		return o.failure("invalid choice: %s (choose from '%s')", pythonRepr(value), strings.Join(o.choices, "', '"))
	}
	if o.text != nil {
		*o.text = value
		return nil
	}
	number, err := pythonInt(value)
	if err != nil {
		return o.failure("invalid int value: %s", pythonRepr(value))
	}
	*o.number = number
	return nil
}

func (o option) failure(format string, args ...any) error {
	name := o.name
	if o.name == "-h" || o.name == "--help" {
		name = "-h/--help"
	}
	return fmt.Errorf("argument "+name+": "+format, args...)
}

func parse(args []string) (Options, error) {
	opts := Options{Tier: "push", Root: ".", Event: "local"}
	table := opts.table()
	var unknown []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--" { // no flags after it, and there are no positional arguments
			unknown = append(unknown, args[i:]...)
			break
		}
		word := classify(args[i], table)
		if len(word.matches) == 0 {
			unknown = append(unknown, args[i])
			continue
		}
		if len(word.matches) > 1 {
			names := make([]string, 0, len(word.matches))
			for _, found := range word.matches {
				names = append(names, found.name)
			}
			return opts, fmt.Errorf("ambiguous option: %s could match %s", args[i], strings.Join(names, ", "))
		}
		found := word.matches[0]
		if found.on != nil {
			if word.hasValue {
				return opts, found.failure("ignored explicit argument %s", pythonRepr(word.value))
			}
			if *found.on = true; opts.Help {
				return opts, nil // whatever follows
			}
			continue
		}
		if !word.hasValue {
			if i++; i == len(args) || classify(args[i], table).flag {
				return opts, found.failure("expected one argument")
			}
			word.value = args[i]
		}
		if err := found.set(word.value); err != nil {
			return opts, err
		}
	}
	if unknown != nil {
		return opts, errors.New("unrecognized arguments: " + strings.Join(unknown, " "))
	}
	return opts, nil
}
