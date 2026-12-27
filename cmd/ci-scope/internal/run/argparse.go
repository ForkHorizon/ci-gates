// How Python's argparse tells a flag from a value, and Python's int and repr of a value.
package run

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// argument is one word of the command line: a flag (known when matches is not empty) or a value.
type argument struct {
	flag     bool
	matches  []option // more than one: an ambiguous prefix
	value    string   // of --flag=value
	hasValue bool
}

var negativeNumber = regexp.MustCompile(`^-\.?\p{Nd}`)

func classify(arg string, table []option) argument {
	if len(arg) < 2 || arg[0] != '-' {
		return argument{}
	}
	name, value, hasValue := strings.Cut(arg, "=")
	word := argument{flag: true, value: value, hasValue: hasValue}
	for _, known := range table {
		if known.name == name {
			word.matches = []option{known}
			return word
		}
		if !known.exact && strings.HasPrefix(known.name, name) {
			word.matches = append(word.matches, known)
		}
	}
	if len(word.matches) == 0 && strings.HasPrefix(arg, "-h") { // -hx is -h -x, but -h- has a value
		return argument{flag: true, matches: table[:1], value: arg[2:], hasValue: arg[2] == '-'}
	}
	// A negative number or a word with a space is a value, unless it is a flag.
	word.flag = len(word.matches) > 0 || !negativeNumber.MatchString(arg) && !strings.Contains(arg, " ")
	return word
}

var integer = regexp.MustCompile(`^[+-]?\d+(?:_\d+)*$`)

// pythonInt is int(text): spaces around the number, single underscores in it and the digits of any script are fine. A
// number too big for int is refused here and not by the server: no config has such a version.
func pythonInt(text string) (int, error) {
	text = result.ASCIIDigits(strings.TrimFunc(text, unicode.IsSpace))
	if !integer.MatchString(text) {
		return 0, strconv.ErrSyntax
	}
	return strconv.Atoi(strings.ReplaceAll(text, "_", ""))
}

// pythonRepr is repr(text).
func pythonRepr(text string) string {
	mark := '\''
	if strings.Contains(text, "'") && !strings.Contains(text, `"`) {
		mark = '"'
	}
	var out strings.Builder
	out.WriteRune(mark)
	for _, r := range text {
		switch {
		case r == mark || r == '\\':
			out.WriteString(`\` + string(r))
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case unicode.IsPrint(r):
			out.WriteRune(r)
		case r < 0x100:
			_, _ = fmt.Fprintf(&out, `\x%02x`, r)
		case r < 0x10000:
			_, _ = fmt.Fprintf(&out, `\u%04x`, r)
		default:
			_, _ = fmt.Fprintf(&out, `\U%08x`, r)
		}
	}
	out.WriteRune(mark)
	return out.String()
}
