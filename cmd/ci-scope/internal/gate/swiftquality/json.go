// Reads JSON as Python's json module does: NaN and Infinity are numbers, and an error has its wording and place.
package swiftquality

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

type syntaxError string

func (e syntaxError) Error() string { return string(e) }

// reader counts in characters, as the places in the errors do.
type reader struct {
	doc []rune
	at  int
}

func (r *reader) fail(message string, at int) error {
	before := r.doc[:min(at, len(r.doc))]
	line, column := 1, at+1
	for index, char := range before {
		if char == '\n' {
			line, column = line+1, at-index
		}
	}
	return syntaxError(fmt.Sprintf("%s: line %d column %d (char %d)", message, line, column, at))
}

// peek is the next character, 0 at the end: a text holds none, or it is an error wherever it stands.
func (r *reader) peek() rune {
	if r.at < len(r.doc) {
		return r.doc[r.at]
	}
	return 0
}

func (r *reader) space() {
	for strings.ContainsRune(" \t\n\r", r.peek()) {
		r.at++
	}
}

// parseJSON is the value of a text: nil, a bool, an integer, a float64, a string, a []any or an *object.
func parseJSON(text string) (any, error) {
	r := &reader{doc: []rune(text)}
	if strings.HasPrefix(text, "\ufeff") {
		return nil, r.fail("Unexpected UTF-8 BOM (decode using utf-8-sig)", 0)
	}
	r.space()
	value, err := r.value()
	if err != nil {
		return nil, err
	}
	if r.space(); r.at < len(r.doc) {
		return nil, r.fail("Extra data", r.at)
	}
	return value, nil
}

var constants = []struct {
	word  string
	value any
}{{"null", nil}, {"true", true}, {"false", false}, {"NaN", nan}, {"Infinity", infinity}, {"-Infinity", -infinity}}

func (r *reader) value() (any, error) {
	switch r.peek() {
	case '"':
		return r.text()
	case '{':
		return r.object()
	case '[':
		return r.array()
	}
	rest := r.doc[r.at:]
	for _, constant := range constants {
		if word := []rune(constant.word); len(rest) >= len(word) && slices.Equal(rest[:len(word)], word) {
			r.at += len(word)
			return constant.value, nil
		}
	}
	return r.number()
}

func (r *reader) number() (any, error) {
	end := r.at // only ASCII may belong to a number, so a part of the document is enough
	for end < len(r.doc) && strings.ContainsRune("+-.0123456789eE", r.doc[end]) {
		end++
	}
	parts := number.FindStringSubmatch(string(r.doc[r.at:end]))
	if parts == nil {
		return nil, r.fail("Expecting value", r.at)
	}
	r.at += len(parts[0])
	if parts[1] != "" {
		value, _ := strconv.ParseFloat(parts[0], 64) // one that is too large is infinite, in Python too
		return value, nil
	}
	if digits := strings.TrimPrefix(parts[0], "-"); len(digits) > 4300 {
		return nil, errors.New("a number with more than 4300 digits")
	} else if digits == "0" {
		return integer("0"), nil
	}
	return integer(parts[0]), nil
}

func (r *reader) object() (any, error) {
	found := &object{}
	r.at++
	if r.space(); r.peek() == '}' {
		r.at++
		return found, nil
	}
	for {
		if r.peek() != '"' {
			return nil, r.fail("Expecting property name enclosed in double quotes", r.at)
		}
		name, err := r.text()
		if err != nil {
			return nil, err
		}
		if r.space(); r.peek() != ':' {
			return nil, r.fail("Expecting ':' delimiter", r.at)
		}
		r.at++
		r.space()
		value, err := r.value()
		if err != nil {
			return nil, err
		}
		found.set(name, value)
		if more, err := r.more('}', "object"); !more {
			return found, err
		}
	}
}

func (r *reader) array() (any, error) {
	found := []any{}
	r.at++
	if r.space(); r.peek() == ']' {
		r.at++
		return found, nil
	}
	for {
		value, err := r.value()
		if err != nil {
			return nil, err
		}
		found = append(found, value)
		if more, err := r.more(']', "array"); !more {
			return found, err
		}
	}
}

// more reads what follows an item: a comma and the start of the next one, or the end.
func (r *reader) more(end rune, kind string) (bool, error) {
	r.space()
	comma := r.at
	switch r.peek() {
	case end:
		r.at++
		return false, nil
	case ',':
		r.at++
		if r.space(); r.peek() == end {
			return false, r.fail("Illegal trailing comma before end of "+kind, comma)
		}
		return true, nil
	}
	return false, r.fail("Expecting ',' delimiter", r.at)
}

var escapes = map[rune]rune{'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t'}

func (r *reader) text() (string, error) {
	var out strings.Builder
	start := r.at
	for r.at++; r.at < len(r.doc); r.at++ {
		char := r.doc[r.at]
		switch {
		case char == '"':
			r.at++
			return out.String(), nil
		case char < 0x20:
			return "", r.fail("Invalid control character at", r.at)
		case char != '\\':
			out.WriteRune(char)
			continue
		}
		if r.at++; r.at == len(r.doc) {
			break
		}
		if r.doc[r.at] == 'u' {
			part, err := r.unicode()
			if err != nil {
				return "", err
			}
			out.WriteString(part)
			continue
		}
		plain, known := escapes[r.doc[r.at]]
		if !known {
			return "", r.fail(`Invalid \escape`, r.at-1)
		}
		out.WriteRune(plain)
	}
	return "", r.fail("Unterminated string starting at", start)
}

// unicode reads \uXXXX from its "u" to its last digit, and the second half of a pair with it.
func (r *reader) unicode() (string, error) {
	char, ok := r.hex(r.at + 1)
	if !ok {
		return "", r.fail(`Invalid \uXXXX escape`, r.at)
	}
	r.at += 4
	if !utf16.IsSurrogate(char) {
		return string(char), nil
	}
	if next := r.at + 1; next+1 < len(r.doc) && r.doc[next] == '\\' && r.doc[next+1] == 'u' {
		if second, ok := r.hex(next + 2); ok && utf16.DecodeRune(char, second) != '\uFFFD' {
			r.at += 6
			return string(utf16.DecodeRune(char, second)), nil
		}
	}
	if char >= 0xdc80 && char <= 0xdcff { // how Python keeps a byte that is not UTF-8
		return string([]byte{byte(char)}), nil
	}
	return "\x00", nil // neither half of a pair can stand in a file name or an argument, and nor can this
}

func (r *reader) hex(at int) (rune, bool) {
	if at+4 > len(r.doc) {
		return 0, false
	}
	digits := string(r.doc[at : at+4])
	value, err := strconv.ParseUint(digits, 16, 16)
	return rune(value), err == nil
}
