// The part of a step's command that lists its tests. The command is cut after the runner's own invocation and that is run
// with the runner's listing option. Only setup (`cd`, `export`, `NAME=value`) may come before it, so nothing else runs
// twice; a command that cannot be cut safely is not listed.
package teststep

import (
	"regexp"
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// The runner's invocation goes on up to one of these: the end of its shell segment, a redirect, a comment, an escape.
const (
	invocationEnd = "&|;\n<>#`()\\"
	noEnd         = `&|;\n<>#` + "`" + `()\\` // the same inside [^...]
)

// invocations has how each runner is started; its first group that matched is the name. What launches pytest and unittest
// (`python3 -m`, `uv run`) stays in front of it, so the same interpreter lists.
var invocations = map[string]*regexp.Regexp{
	"cargo":      result.Pattern(`{<}(cargo{s}+(?:\+{S}+{s}+)?test){>}`),
	pytest:       result.Pattern(`(?:^|[^{W}./:=-])(py\.test|pytest)(?:$|[^{W}:.-])`),
	unittest:     result.Pattern(`(-m{s}+unittest){>}`),
	vitest:       result.Pattern(`(?:^|[^{W}./:=-])(?:(vitest{s}+run){>}|(vitest)(?:$|[^{W}:.@-]))`),
	"go":         result.Pattern(`{<}(go{s}+test){>}`),
	"swift":      result.Pattern(`{<}(swift{s}+test){>}`),
	"xcodebuild": result.Pattern(`{<}(xcodebuild(?:[^{W}` + noEnd + `][^` + noEnd + `]*?)?[^{W}` + noEnd + `-]test)(?:$|[^{W}-])`),
}

// filters are options that the listing would not honour: it would list more than the run runs, or print JSON.
var filters = map[string]*regexp.Regexp{
	"go":    regexp.MustCompile(`^--?(?:test\.)?(?:run|skip|json)(?:=|$)`),
	"swift": regexp.MustCompile(`^--(?:filter|skip)(?:=|$)`),
	// a clean would make the run build it all again; a result bundle left by the listing would make the run refuse
	"xcodebuild": regexp.MustCompile(`^(?:-(?:only|skip)-testing|clean$|-resultBundlePath$)`),
}

var (
	separator = regexp.MustCompile(`&&|\|\||;|\n`)
	unsafe    = regexp.MustCompile("[`<>]" + `|\$\(|(?:^|[^&|])[&|](?:$|[^&|])`) // a redirect, a substitution, a lone & or |
	// What may follow the invocation: closing subshells, then the end or the next command, which is dropped.
	closing   = regexp.MustCompile(`^[ \t]*((?:\)[ \t]*)*)(?:$|&&|\|\||;|\n)`)
	vitestRun = result.Pattern(`^vitest(?:{s}+run)?`)
	python    = result.Pattern(`^(?:{S}*/)?python[{d}.]*$`)
)

// What may launch the runner in its own command: `uv run pytest`, `npx vitest`, `env A=1 cargo test`.
var (
	launchers = []string{"env", "exec", "time", "nice", "uv", "uvx", "poetry", "pipenv", "hatch", "rye", "npx", "pnpm",
		"yarn", "npm", "bun", "bunx", "xcrun"}
	pythonTools = []string{"uv", "poetry", "pipenv", "hatch", "rye"}
	recursive   = []string{"-r", "--recursive", "--workspaces", "-ws"} // a run per package: all would write one listing file
	scriptFirst = []string{"npm", "pnpm", "yarn", "bun"}               // `pnpm vitest` prefers a package.json script so named
)

// invocationOf is where a runner's first invocation begins and ends; 0, 0 without one.
func invocationOf(runner, text string) (start, end int) {
	pattern := invocations[runner]
	if pattern == nil {
		return 0, 0
	}
	found := pattern.FindStringSubmatchIndex(text)
	if found == nil {
		return 0, 0
	}
	at := 2
	for found[at] < 0 {
		at += 2
	}
	start, end = found[at], found[at+1]
	if stop := strings.IndexAny(text[end:], invocationEnd); stop >= 0 {
		return start, end + stop
	}
	return start, len(text)
}

// listable says whether only setup comes before the runner, no filter that its listing ignores is set, and the runner does
// not run again later: a listing of its first run would not be the step's total.
func listable(runner, text string, start, end int) bool {
	if filter := filters[runner]; filter != nil && slices.ContainsFunc(words(text[start:end]), filter.MatchString) {
		return false
	}
	// The rest begins with a character that ends an invocation, so no name is cut in two here.
	return setupOnly(text[:start]) && !invocations[runner].MatchString(text[end:])
}

// setupOnly says whether what comes before the runner only sets the scene: run twice, it does no harm. Nothing may run in
// the background, through a pipe, a redirect or a command substitution.
func setupOnly(prefix string) bool {
	// An open quote: the runner is somebody's argument.
	if unsafe.MatchString(prefix) || strings.Count(prefix, "'")%2 != 0 || strings.Count(prefix, `"`)%2 != 0 {
		return false
	}
	segments := separator.Split(prefix, -1)
	last := len(segments) - 1 // the start of the runner's own command
	for _, segment := range segments[:last] {
		if parts := commandWords(segment); len(parts) > 0 && !command.IsSetup(parts[0]) {
			return false
		}
	}
	return launched(commandWords(segments[last]))
}

// launched says whether the words before the runner in its own command only launch it: a launcher, its options with their
// values, `exec` or `dlx`, `run` after a Python tool (`npm run vitest` would run a script so named), settings of `env`.
func launched(parts []string) bool {
	if len(parts) == 0 {
		return true
	}
	first := parts[0]
	if !slices.Contains(launchers, first) && !python.MatchString(first) {
		return false
	}
	verb := func(word string) bool {
		return word == "exec" || word == "dlx" || word == "x" || word == "run" && slices.Contains(pythonTools, first)
	}
	if slices.Contains(scriptFirst, first) && !slices.ContainsFunc(parts, verb) ||
		slices.ContainsFunc(parts, func(word string) bool { return slices.Contains(recursive, word) }) {
		return false
	}
	for at, word := range parts[1:] {
		before := parts[at]
		value := strings.HasPrefix(before, "-") && !strings.Contains(before, "=") && before != "-m" && before != "-c"
		if !strings.HasPrefix(word, "-") && !verb(word) && !value && !(first == "env" && command.IsAssignment(word)) {
			return false
		}
	}
	return true
}

func words(text string) []string { return strings.FieldsFunc(text, result.IsSpace) }

var unquoted = strings.NewReplacer("(", " ", `"`, "", "'", "")

// commandWords are the words of a shell segment behind its leading `NAME=value`.
func commandWords(segment string) []string {
	parts := words(unquoted.Replace(segment))
	for len(parts) > 0 && command.IsAssignment(parts[0]) {
		parts = parts[1:]
	}
	return parts
}

// wholeStep says whether a command is the runner alone, after setup: what it announces is then the whole step's total.
func wholeStep(runner, text string) bool {
	start, end := invocationOf(runner, text)
	return end > 0 && listable(runner, text, start, end) && strings.Trim(text[end:], " \t\n)") == ""
}

// listingScript is the script that lists the tests of a step's command, writing to output where the runner needs a file;
// "" when the runner cannot tell or something other than setup would run.
func listingScript(runner, text, output string) string {
	start, end := invocationOf(runner, text)
	if end == 0 {
		return ""
	}
	closers := closing.FindStringSubmatch(text[end:]) // a redirect, a pipe or a comment would bend the listing
	if closers == nil || !listable(runner, text, start, end) {
		return ""
	}
	invocation := strings.TrimRightFunc(text[start:end], result.IsSpace)
	switch runner {
	case "cargo":
		if !slices.Contains(words(invocation), "--") {
			invocation += " --"
		}
		invocation += " --list"
	case pytest:
		invocation += " --collect-only"
	case unittest:
		_, arguments, _ := strings.Cut(invocation, unittest)
		invocation = "-m ci_scope_unittest_list" + arguments
	case vitest:
		invocation = "vitest list --json=" + shellQuote(output) + invocation[len(vitestRun.FindString(invocation)):]
	case "go":
		invocation += " -list ."
	case "swift":
		invocation += " --list-tests"
	case "xcodebuild":
		invocation += " -enumerate-tests -test-enumeration-style flat -test-enumeration-format json" +
			" -test-enumeration-output-path " + shellQuote(output)
	}
	return text[:start] + invocation + closers[1]
}

// shellText is a step's command as one shell script: its own text when it is `sh -c`, else its words quoted.
func shellText(argv []string) string {
	if len(argv) == 3 && (argv[0] == "/bin/sh" || argv[0] == "sh") && argv[1] == "-c" {
		return argv[2]
	}
	quoted := make([]string, 0, len(argv))
	for _, word := range argv {
		quoted = append(quoted, shellQuote(word))
	}
	return strings.Join(quoted, " ")
}
