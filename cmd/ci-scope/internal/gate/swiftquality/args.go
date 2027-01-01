// The command line, read by the rules of Python's argparse.
package swiftquality

import (
	"fmt"
	"slices"
	"strings"
)

const (
	usage = "usage: ci-scope gate swift-quality [-h] [--stage {all,build,format,dead-code}] [--mode {all,changed,worktree}]\n" +
		"                                   [--base BASE] [--head HEAD] [--config CONFIG] [--root ROOT]"
	help = usage + `

Run Swift build, format, and dead-code gates.

options:
  -h, --help            show this help message and exit
  --stage {all,build,format,dead-code}
  --mode {all,changed,worktree}
  --base BASE           Base ref for changed mode.
  --head HEAD           Head ref for changed mode.
  --config CONFIG
  --root ROOT`
)

var (
	flagNames = []string{"--help", "--stage", "--mode", "--base", "--head", "--config", "--root"}
	choices   = map[string][]any{
		"--stage": {"all", "build", "format", "dead-code"},
		"--mode":  {"all", "changed", "worktree"},
	}
)

type options struct{ stage, mode, base, head, config, root string }

// parse stops at the first error or --help; an unknown argument is reported when all others are fine.
func (g *gate) parse(args []string) (options, error) {
	opts := options{stage: "all", mode: "all", base: "origin/main", head: "HEAD", config: ".swift-quality-gate.json", root: "."}
	targets := map[string]*string{"--stage": &opts.stage, "--mode": &opts.mode, "--base": &opts.base, "--head": &opts.head,
		"--config": &opts.config, "--root": &opts.root}
	var unknown []string
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		if word == "--" {
			unknown = append(append(unknown, word), args...)
			break
		}
		name, value, given := flagOf(word)
		switch {
		case strings.Contains(name, ", "):
			return opts, g.usageError(fmt.Sprintf("ambiguous option: %s could match %s", word, name))
		case name == "":
			unknown = append(unknown, word)
			continue
		case name == "--help" && given:
			return opts, g.usageError("argument -h/--help: ignored explicit argument " + quote(value))
		case name == "--help":
			g.print(help)
			return opts, exit(0)
		case !given && (len(args) == 0 || looksLikeFlag(args[0])):
			return opts, g.usageError("argument " + name + ": expected one argument")
		case !given:
			value, args = args[0], args[1:]
		}
		if allowed := choices[name]; allowed != nil && !slices.Contains(allowed, any(value)) {
			listed := strings.Trim(repr(allowed), "[]")
			return opts, g.usageError(fmt.Sprintf("argument %s: invalid choice: %s (choose from %s)", name, quote(value), listed))
		}
		*targets[name] = value
	}
	if len(unknown) > 0 {
		return opts, g.usageError("unrecognized arguments: " + strings.Join(unknown, " "))
	}
	return opts, nil
}

func (g *gate) usageError(message string) error {
	_, _ = fmt.Fprintf(g.errOut, "%s\nci-scope gate swift-quality: error: %s\n", usage, escapeBytes(message, `\udc%02x`))
	return exit(2)
}

// flagOf is the flag a word names, also shortened as far as it stays the only one, and the value after its "=". It is
// "" for another word, and the list of flags a shortened one could be.
func flagOf(word string) (name, value string, given bool) {
	if word == "-h" {
		return "--help", "", false
	}
	if !strings.HasPrefix(word, "--") {
		return "", "", false
	}
	start, value, given := strings.Cut(word, "=")
	if slices.Contains(flagNames, start) {
		return start, value, given
	}
	var found []string
	for _, flag := range flagNames {
		if strings.HasPrefix(flag, start) {
			found = append(found, flag)
		}
	}
	return strings.Join(found, ", "), value, given
}

// looksLikeFlag says that a word cannot be the value of the flag before it: it starts with "-", and is neither "-" alone
// nor a negative number nor a text with a space.
func looksLikeFlag(word string) bool {
	if len(word) < 2 || word[0] != '-' {
		return false
	}
	name, _, _ := flagOf(word)
	return name != "" || !strings.Contains(word, " ") && !negativeNumber.MatchString(word)
}
