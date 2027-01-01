// Writing JSON as json.dumps(value, indent=2, ensure_ascii=False) + "\n" does: only what JSON requires is escaped.
package agenthooks

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

func encodeJSON(value any) string { return string(appendJSON(nil, value, "\n")) + "\n" }

// appendJSON writes value; newline is a line end plus the indent of the line value starts on.
func appendJSON(out []byte, value any, newline string) []byte {
	switch value := value.(type) {
	case nil:
		return append(out, "null"...)
	case bool:
		return strconv.AppendBool(out, value)
	case integer:
		return append(out, value...)
	case float64:
		return append(out, floatText(value)...)
	case string:
		return appendString(out, value)
	case []any:
		if len(value) == 0 {
			return append(out, "[]"...)
		}
		for i, item := range value {
			out = append(append(out, "[,"[min(i, 1)]), newline+"  "...)
			out = appendJSON(out, item, newline+"  ")
		}
		return append(append(out, newline...), ']')
	case *object:
		if len(value.keys) == 0 {
			return append(out, "{}"...)
		}
		for i, key := range value.keys {
			out = append(append(out, "{,"[min(i, 1)]), newline+"  "...)
			out = append(appendString(out, key), ": "...)
			out = appendJSON(out, value.values[key], newline+"  ")
		}
		return append(append(out, newline...), '}')
	}
	panic(fmt.Sprintf("no JSON value: %T", value))
}

func appendString(out []byte, text string) []byte {
	out = append(out, '"')
	for i := range len(text) {
		char := text[i]
		if short := strings.IndexByte("\"\\\b\f\n\r\t", char); short >= 0 {
			out = append(out, '\\', `"\bfnrt`[short])
		} else if char < 0x20 {
			out = fmt.Appendf(out, `\u%04x`, char)
		} else {
			out = append(out, char)
		}
	}
	return append(out, '"')
}

// floatText is Python's repr of a float: the shortest digits that read back the same, 1.0 with its point.
func floatText(number float64) string {
	switch {
	case math.IsNaN(number):
		return "NaN"
	case math.IsInf(number, 0):
		return strings.TrimPrefix(strconv.FormatFloat(number, 'f', -1, 64), "+") + "inity"
	}
	scientific := strconv.FormatFloat(number, 'e', -1, 64)
	_, power, _ := strings.Cut(scientific, "e")
	if exponent, err := strconv.Atoi(power); err != nil || exponent < -4 || exponent >= 16 {
		return scientific
	}
	plain := strconv.FormatFloat(number, 'f', -1, 64)
	if !strings.Contains(plain, ".") {
		plain += ".0"
	}
	return plain
}
