// The text of a command that ran too long. Python prints its whole argument list, Go its label.
package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/comparekit"
)

// rewritePythonTimeout is the name explained.json gives to pythonTimeout.
const rewritePythonTimeout = "python-timeout"

const pythonText = `(?:'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*")`

var (
	timedOut   = regexp.MustCompile(`Command '(\[` + pythonText + `(?:, ` + pythonText + `)*\])' timed out after (\d+) seconds`)
	oneText    = regexp.MustCompile(pythonText)
	textEscape = regexp.MustCompile(`\\(?:x[0-9a-f]{2}|u[0-9a-f]{4}|U[0-9a-f]{8}|.)`)
)

// pythonTimeout says it as Go does: the same limit, and the label Go gives to that very list. A list that was cut keeps
// Python's text, as nobody knows which command it was.
func pythonTimeout(text string) string {
	return timedOut.ReplaceAllStringFunc(text, func(found string) string {
		parts := timedOut.FindStringSubmatch(found)
		if strings.Contains(parts[1], "…") {
			return found
		}
		var argv []string
		for _, one := range oneText.FindAllString(parts[1], -1) {
			argv = append(argv, textEscape.ReplaceAllStringFunc(one[1:len(one)-1], unescape))
		}
		return fmt.Sprintf("command timed out after %s seconds: %s", parts[2], comparekit.Label(argv))
	})
}

func unescape(escape string) string {
	switch letter := escape[1:]; letter {
	case "n":
		return "\n"
	case "r":
		return "\r"
	case "t":
		return "\t"
	default:
		if code, err := strconv.ParseUint(letter[1:], 16, 32); err == nil {
			return string(rune(code))
		}
		return letter
	}
}
