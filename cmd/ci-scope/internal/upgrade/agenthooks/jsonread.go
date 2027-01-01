// Reading JSON as Python's json.loads does: key order kept, its numbers, its error texts with its positions.
package agenthooks

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

// decoder walks over characters, not bytes: Python's positions count characters.
type decoder struct {
	text []rune
	at   int
}

func decodeJSON(text string) (any, error) {
	d := &decoder{text: []rune(text)}
	if strings.HasPrefix(text, "\uFEFF") {
		return nil, d.fail("Unexpected UTF-8 BOM (decode using utf-8-sig)", 0)
	}
	d.space()
	value, err := d.value()
	if err != nil {
		return nil, err
	}
	if d.space(); d.at != len(d.text) {
		return nil, d.fail("Extra data", d.at)
	}
	return value, nil
}

func (d *decoder) fail(reason string, at int) error {
	line, column := 1, at+1
	for i, char := range d.text[:at] {
		if char == '\n' {
			line, column = line+1, at-i
		}
	}
	return fmt.Errorf("%s: line %d column %d (char %d)", reason, line, column, at)
}

func (d *decoder) space() {
	for d.next(' ') || d.next('\t') || d.next('\n') || d.next('\r') {
		d.at++
	}
}

func (d *decoder) next(char rune) bool { return d.at < len(d.text) && d.text[d.at] == char }

func (d *decoder) digit() bool {
	return d.at < len(d.text) && d.text[d.at] >= '0' && d.text[d.at] <= '9'
}

func (d *decoder) word(word string) bool {
	end := d.at + len(word)
	if end > len(d.text) || string(d.text[d.at:end]) != word {
		return false
	}
	d.at = end
	return true
}

func (d *decoder) value() (any, error) {
	switch {
	case d.next('"'):
		return d.str()
	case d.next('{'):
		return d.object()
	case d.next('['):
		return d.array()
	case d.word("null"):
		return nil, nil
	case d.word("true"):
		return true, nil
	case d.word("false"):
		return false, nil
	case d.word("NaN"): // Python reads and writes these three
		return math.NaN(), nil
	case d.word("Infinity"):
		return math.Inf(1), nil
	case d.word("-Infinity"):
		return math.Inf(-1), nil
	}
	return d.number()
}

func (d *decoder) number() (any, error) {
	start := d.at
	if d.next('-') {
		d.at++
	}
	switch {
	case d.next('0'):
		d.at++
	case d.digit():
		d.digits()
	default:
		d.at = start
		return nil, d.fail("Expecting value", start)
	}
	whole := d.at
	if d.next('.') {
		if d.at++; !d.digits() {
			d.at-- // the point is not part of the number
		}
	}
	mantissa := d.at
	if d.next('e') || d.next('E') {
		if d.at++; d.next('+') || d.next('-') {
			d.at++
		}
		if !d.digits() {
			d.at = mantissa
		}
	}
	text := string(d.text[start:d.at])
	if d.at == whole {
		return newInteger(text)
	}
	value, _ := strconv.ParseFloat(text, 64) // too large is infinity, as in Python
	return value, nil
}

func (d *decoder) digits() bool {
	start := d.at
	for d.digit() {
		d.at++
	}
	return d.at > start
}

// newInteger refuses what Python's int() refuses: it reads at most 4300 digits.
func newInteger(text string) (any, error) {
	if count := len(strings.TrimPrefix(text, "-")); count > 4300 {
		return nil, fmt.Errorf("Exceeds the limit (4300 digits) for integer string conversion: value has %d digits;"+
			" use sys.set_int_max_str_digits() to increase the limit", count)
	}
	if text == "-0" {
		text = "0"
	}
	return integer(text), nil
}

func (d *decoder) object() (any, error) {
	result := new(object)
	d.at++
	if d.space(); d.next('}') {
		d.at++
		return result, nil
	}
	for {
		if !d.next('"') {
			return nil, d.fail("Expecting property name enclosed in double quotes", d.at)
		}
		key, err := d.str()
		if err != nil {
			return nil, err
		}
		if d.space(); !d.next(':') {
			return nil, d.fail("Expecting ':' delimiter", d.at)
		}
		d.at++
		d.space()
		value, err := d.value()
		if err != nil {
			return nil, err
		}
		result.set(key, value)
		if done, err := d.separator('}', "object"); done || err != nil {
			return result, err
		}
	}
}

func (d *decoder) array() (any, error) {
	result := []any{}
	d.at++
	if d.space(); d.next(']') {
		d.at++
		return result, nil
	}
	for {
		value, err := d.value()
		if err != nil {
			return nil, err
		}
		result = append(result, value)
		if done, err := d.separator(']', "array"); done || err != nil {
			return result, err
		}
	}
}

// separator reads the comma after an item, or the closing bracket.
func (d *decoder) separator(closing rune, kind string) (done bool, err error) {
	if d.space(); d.next(closing) {
		d.at++
		return true, nil
	}
	if !d.next(',') {
		return false, d.fail("Expecting ',' delimiter", d.at)
	}
	comma := d.at
	d.at++
	if d.space(); d.next(closing) {
		return false, d.fail("Illegal trailing comma before end of "+kind, comma)
	}
	return false, nil
}

var escapes = map[rune]byte{'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t'}

func (d *decoder) str() (string, error) {
	var out []byte
	begin := d.at
	for d.at++; d.at < len(d.text); d.at++ {
		switch char := d.text[d.at]; {
		case char == '"':
			d.at++
			return string(out), nil
		case char <= 0x1f:
			return "", d.fail("Invalid control character at", d.at)
		case char != '\\':
			out = appendRune(out, char)
			continue
		}
		if d.at++; d.at == len(d.text) {
			break
		}
		if d.next('u') {
			char, err := d.unicodeEscape()
			if err != nil {
				return "", err
			}
			out = appendRune(out, char)
			continue
		}
		plain, known := escapes[d.text[d.at]]
		if !known {
			return "", d.fail(`Invalid \escape`, d.at-1)
		}
		out = append(out, plain)
	}
	return "", d.fail("Unterminated string starting at", begin)
}

// unicodeEscape reads the escape whose u is the current character, and the other half of a surrogate pair when it
// follows; it ends on the last digit.
func (d *decoder) unicodeEscape() (rune, error) {
	first, ok := d.hex(d.at + 1)
	if !ok {
		return 0, d.fail(`Invalid \uXXXX escape`, d.at)
	}
	d.at += 4
	if first < 0xD800 || first > 0xDBFF || d.at+7 >= len(d.text) || d.text[d.at+1] != '\\' || d.text[d.at+2] != 'u' {
		return first, nil
	}
	second, ok := d.hex(d.at + 3)
	if !ok {
		return 0, d.fail(`Invalid \uXXXX escape`, d.at+2)
	}
	if second < 0xDC00 || second > 0xDFFF {
		return first, nil
	}
	d.at += 6
	return utf16.DecodeRune(first, second), nil
}

// hex reads four digits.
func (d *decoder) hex(at int) (value rune, ok bool) {
	if at+4 > len(d.text) {
		return 0, false
	}
	for _, char := range d.text[at : at+4] {
		digit := strings.IndexRune("0123456789abcdef0123456789ABCDEF", char)
		if digit < 0 {
			return 0, false
		}
		value = value<<4 | rune(digit%16)
	}
	return value, true
}
