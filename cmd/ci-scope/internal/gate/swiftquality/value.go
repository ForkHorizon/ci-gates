// A JSON value and what Python makes of it: its text, whether it counts as true, its items.
package swiftquality

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// object is a JSON object whose names keep their order.
type object struct {
	names  []string
	values map[string]any
}

func (o *object) set(name string, value any) {
	if o.values == nil {
		o.values = map[string]any{}
	}
	if _, known := o.values[name]; !known {
		o.names = append(o.names, name)
	}
	o.values[name] = value
}

// integer is a whole number of any size, as Python writes it.
type integer string

var (
	nan, infinity  = math.NaN(), math.Inf(1)
	number         = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)((?:\.[0-9]+)?(?:[eE][-+]?[0-9]+)?)`)
	negativeNumber = regexp.MustCompile(`^-(?:\d+(?:_\d+)*(?:\.\d+(?:_\d+)*)?|\.\d+(?:_\d+)*)$`)
)

// truth is bool(value).
func truth(value any) bool {
	switch value := value.(type) {
	case bool:
		return value
	case integer:
		return value != "0"
	case float64:
		return value != 0
	case string:
		return value != ""
	case []any:
		return len(value) > 0
	case *object:
		return len(value.names) > 0
	}
	return false
}

// text is str(value).
func text(value any) string {
	if text, isText := value.(string); isText {
		return text
	}
	return repr(value)
}

func repr(value any) string {
	var items []string
	switch value := value.(type) {
	case bool:
		return strings.ToUpper(strconv.FormatBool(value)[:1]) + strconv.FormatBool(value)[1:]
	case integer:
		return string(value)
	case float64:
		return float(value)
	case string:
		return quote(value)
	case []any:
		for _, item := range value {
			items = append(items, repr(item))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case *object:
		for _, name := range value.names {
			items = append(items, quote(name)+": "+repr(value.values[name]))
		}
		return "{" + strings.Join(items, ", ") + "}"
	}
	return "None"
}

func float(value float64) string {
	switch {
	case math.IsNaN(value):
		return "nan"
	case math.IsInf(value, 0):
		return strings.TrimPrefix(strings.ToLower(strconv.FormatFloat(value, 'f', -1, 64)), "+")
	case value != 0 && (math.Abs(value) < 1e-4 || math.Abs(value) >= 1e16):
		return strconv.FormatFloat(value, 'e', -1, 64)
	}
	plain := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.Contains(plain, ".") {
		plain += ".0"
	}
	return plain
}

// quote is repr of a text.
func quote(value string) string {
	mark := '\''
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		mark = '"'
	}
	var out strings.Builder
	out.WriteRune(mark)
	for _, char := range characters(value) {
		switch {
		case char == mark || char == '\\':
			out.WriteString(`\` + string(char))
		case char == '\n':
			out.WriteString(`\n`)
		case char == '\r':
			out.WriteString(`\r`)
		case char == '\t':
			out.WriteString(`\t`)
		case unicode.IsPrint(char):
			out.WriteRune(char)
		case char <= 0xff:
			_, _ = fmt.Fprintf(&out, `\x%02x`, char)
		case char <= 0xffff:
			_, _ = fmt.Fprintf(&out, `\u%04x`, char)
		default:
			_, _ = fmt.Fprintf(&out, `\U%08x`, char)
		}
	}
	out.WriteRune(mark)
	return out.String()
}

// list is list(value): the characters of a text, the names of an object.
func list(value any) ([]any, error) {
	items := []any{}
	switch value := value.(type) {
	case []any:
		return value, nil
	case string:
		for len(value) > 0 {
			size := characterSize(value)
			items = append(items, value[:size])
			value = value[size:]
		}
		return items, nil
	case *object:
		for _, name := range value.names {
			items = append(items, name)
		}
		return items, nil
	}
	return nil, errors.New(repr(value) + " is not a list")
}
