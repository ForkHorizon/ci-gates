// A short name for a command: "ruff check", "go vet (agent)", "swift-quality-gate build", "swift test".
package command

import (
	"regexp"
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var (
	shellBreak = regexp.MustCompile(`&&|\|\||;|\|`)
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	subcommand = regexp.MustCompile(`^[a-z][a-z-]*$`)
	shellSetup = []string{"export", "cd", "set", "source", ".", "pushd", "unset"}
	shells     = []string{"sh", "bash", "zsh"}
	parens     = strings.NewReplacer("(", " ", ")", " ")
)

// Label names a check's command by its tool, never by a path.
func Label(argv []string) string {
	if len(argv) == 0 {
		return "command"
	}
	if len(argv) > 4 && argv[0] == "sh" && argv[1] == "-c" { // go-quality runs each tool inside its module folder
		label := Label(argv[4:])
		if module := baseName(argv[3]); module != "" {
			label += " (" + module + ")"
		}
		return label
	}
	name, rest := baseName(argv[0]), argv[1:]
	switch {
	case len(argv) == 3 && slices.Contains(shells, name) && argv[1] == "-c":
		return shellLabel(argv[2])
	case strings.HasPrefix(name, "python") && len(rest) > 0:
		return pythonLabel(rest)
	case name == "node" && len(rest) > 0:
		return stem(rest[0])
	case len(rest) > 0 && subcommand.MatchString(rest[0]):
		return name + " " + rest[0]
	}
	return name
}

// shellLabel names a shell command by its first real step, past `export` and `cd`, `env` and `NAME=value`.
func shellLabel(script string) string {
	for _, segment := range shellBreak.Split(script, -1) {
		words := strings.FieldsFunc(parens.Replace(segment), result.IsSpace)
		for len(words) > 0 && (words[0] == "env" || assignment.MatchString(words[0])) {
			words = words[1:]
		}
		if len(words) > 0 && !slices.Contains(shellSetup, words[0]) {
			return Label(words)
		}
	}
	return "command"
}

// pythonLabel: `-c ...` is python, `-m pytest` pytest, a gate script its name and stage.
func pythonLabel(args []string) string {
	if args[0] == "-c" {
		return "python"
	}
	if args[0] == "-m" && len(args) > 1 {
		return args[1]
	}
	if at := slices.Index(args[1:], "--stage"); at >= 0 && at+2 < len(args) {
		return stem(args[0]) + " " + args[at+2]
	}
	return stem(args[0])
}

// BaseName is the last part of a path, "" for "/" and ".".
func BaseName(path string) string { return baseName(path) }

// IsSetup says whether a word of a shell command begins one that only sets the scene: "cd", "export", "NAME=value".
func IsSetup(word string) bool {
	return slices.Contains(shellSetup, word) || IsAssignment(word)
}

// IsAssignment says whether a word of a shell command begins with "NAME=".
func IsAssignment(word string) bool { return assignment.MatchString(word) }

// IsShell says whether a program is a shell that takes a script behind -c.
func IsShell(program string) bool { return slices.Contains(shells, baseName(program)) }

// baseName is Python's Path(path).name: "" for "/" and ".".
func baseName(path string) string {
	parts := strings.Split(path, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] != "" && parts[i] != "." {
			return parts[i]
		}
	}
	return ""
}

func stem(path string) string {
	name := baseName(path)
	if dot := strings.LastIndex(name, "."); strings.Trim(name[:max(dot, 0)], ".") != "" {
		return name[:dot]
	}
	return name
}
