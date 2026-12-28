// How many tests a bare `cargo test` will run, asked before it runs, so its live count has one fixed total: cargo announces
// the tests of each binary only when that binary starts. The listing builds the same targets with the same flags and
// environment, so the run that follows compiles nothing again.
package teststep

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var (
	cargoTest   = result.Pattern(`(?:^|[^{W}])(cargo{s}+(?:\+{S}+{s}+)?test)`)
	commandEnd  = regexp.MustCompile(`[&|;]`)
	segmentEnd  = regexp.MustCompile(`&&|\|\||;`)
	cargoListed = result.Pattern(`^({d}+) tests?, ({d}+) benchmarks?$`)
	shellSafe   = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)
)

// CargoListing is the shell script that lists the tests a command would run. There is none, "", when it runs no cargo test
// or when something other than setup (cd, export, NAME=value) comes before that and would run twice.
func CargoListing(argv []string) string {
	script := ""
	switch {
	case len(argv) > 1 && command.BaseName(argv[0]) == "cargo" && argv[1] == "test":
		quoted := make([]string, 0, len(argv))
		for _, word := range argv {
			quoted = append(quoted, shellQuote(word))
		}
		script = strings.Join(quoted, " ")
	case len(argv) == 3 && command.IsShell(argv[0]) && argv[1] == "-c":
		start, end := findCargoTest(argv[2])
		if end == 0 {
			return ""
		}
		for _, segment := range segmentEnd.Split(argv[2][:start], -1) {
			if words := strings.FieldsFunc(segment, result.IsSpace); len(words) > 0 && !command.IsSetup(words[0]) {
				return ""
			}
		}
		script = strings.TrimRightFunc(argv[2][:end], result.IsSpace)
	default:
		return ""
	}
	if slices.Contains(strings.FieldsFunc(script, result.IsSpace), "--") {
		return script + " --list"
	}
	return script + " -- --list"
}

// findCargoTest is where the first cargo test begins and where its command ends; 0, 0 without one.
func findCargoTest(script string) (start, end int) {
	for from := 0; ; {
		found := cargoTest.FindStringSubmatchIndex(script[from:])
		if found == nil {
			return 0, 0
		}
		start, end = from+found[2], from+found[3]
		if !wordFirst.MatchString(script[end:]) { // not "cargo tests"
			break
		}
		from = start + 1
	}
	if stop := commandEnd.FindStringIndex(script[end:]); stop != nil {
		return start, end + stop[0]
	}
	return start, len(script)
}

// shellQuote is Python's shlex.quote.
func shellQuote(word string) string {
	if shellSafe.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'"
}

// CargoTotal is the number of tests the cargo test of a command will run (benches too: test mode runs them once), nil when
// there is none or the listing fails. Only while somebody listens. The listing's build progress is sent like the command's own.
func CargoTotal(ctx context.Context, spec command.Spec) *int {
	script := CargoListing(spec.Argv)
	if spec.Activity == nil || script == "" {
		return nil
	}
	total, listed := 0, false
	spec.Argv, spec.Announced = []string{"/bin/sh", "-c", script}, true
	spec.Line = func(line string) *command.Event {
		if found := cargoListed.FindStringSubmatch(line); found != nil {
			total, listed = total+number(found[1])+number(found[2]), true
		}
		return nil
	}
	if command.Run(ctx, spec).Code != 0 || !listed {
		return nil
	}
	return &total
}
