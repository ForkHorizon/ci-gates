// The part of a package.json that counts, written exactly as Python's json.dumps writes it.
package protectedfiles

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// packageJSONScope is the scripts and the eslint config; every script counts, since a check may run any of them.
func packageJSONScope(content string) string {
	parsed, err := DecodeJSON(content)
	if err != nil || HalfSurrogate(content) {
		return content // not readable, so every byte counts
	}
	document, _ := parsed.(map[string]any)
	scripts, isObject := document["scripts"].(map[string]any)
	if !isObject {
		scripts = map[string]any{}
	}
	var out strings.Builder
	writeJSON(&out, map[string]any{"scripts": scripts, "eslintConfig": document["eslintConfig"]})
	return out.String()
}

// DecodeJSON reads one JSON document and keeps its numbers as they are written.
func DecodeJSON(content string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("text after the JSON document")
	}
	return parsed, nil
}

// HalfSurrogate finds an escape such as \ud800 without its other half. Go decodes every one of them to the same
// character, so two different scripts would look alike.
func HalfSurrogate(content string) bool {
	unit := func(at int) uint64 {
		if at+6 > len(content) || content[at:at+2] != `\u` {
			return 0
		}
		value, _ := strconv.ParseUint(content[at+2:at+6], 16, 16)
		return value
	}
	for at := 0; at < len(content); at++ {
		if content[at] != '\\' {
			continue
		}
		switch value := unit(at); {
		case value >= 0xd800 && value < 0xdc00:
			if low := unit(at + 6); low < 0xdc00 || low > 0xdfff {
				return true
			}
			at += 11
		case value >= 0xdc00 && value <= 0xdfff:
			return true
		default:
			at++ // the escaped character
		}
	}
	return false
}

// writeJSON is json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=False).
func writeJSON(out *strings.Builder, value any) {
	switch value := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		out.WriteString(strconv.FormatBool(value))
	case json.Number:
		out.WriteString(pythonNumber(value.String()))
	case string:
		writeJSONString(out, value)
	case []any:
		out.WriteByte('[')
		for index, item := range value {
			writeComma(out, index)
			writeJSON(out, item)
		}
		out.WriteByte(']')
	case map[string]any:
		out.WriteByte('{')
		for index, key := range slices.Sorted(maps.Keys(value)) {
			writeComma(out, index)
			writeJSONString(out, key)
			out.WriteByte(':')
			writeJSON(out, value[key])
		}
		out.WriteByte('}')
	}
}

func writeComma(out *strings.Builder, index int) {
	if index > 0 {
		out.WriteByte(',')
	}
}

// goOnlyEscapes undoes the two escapes Go writes and Python does not. An escaped backslash is kept as a pair.
var goOnlyEscapes = strings.NewReplacer(`\\`, `\\`, `\u2028`, "\u2028", `\u2029`, "\u2029")

func writeJSONString(out *strings.Builder, text string) {
	var quoted strings.Builder
	encoder := json.NewEncoder(&quoted)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(text) // a string always encodes
	out.WriteString(goOnlyEscapes.Replace(strings.TrimSuffix(quoted.String(), "\n")))
}

// pythonNumber writes a JSON number as Python's int or float does.
func pythonNumber(text string) string {
	if !strings.ContainsAny(text, ".eE") {
		if text == "-0" {
			return "0"
		}
		return text
	}
	number, _ := strconv.ParseFloat(text, 64) // out of range gives an infinity, as in Python
	size := math.Abs(number)
	switch {
	case math.IsInf(number, 1):
		return "Infinity"
	case math.IsInf(number, -1):
		return "-Infinity"
	case size != 0 && (size < 1e-4 || size >= 1e16):
		return strconv.FormatFloat(number, 'e', -1, 64)
	}
	written := strconv.FormatFloat(number, 'f', -1, 64)
	if !strings.Contains(written, ".") {
		written += ".0"
	}
	return written
}
