// Text rules of Python's str type and re module, where Go's differ: the output must equal the Python run path's.
package result

import (
	"strings"
	"unicode"
)

// isSpace is Python's str.isspace, which also counts the four separators U+001C to U+001F.
func isSpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

func strip(text string) string { return strings.TrimFunc(text, isSpace) }

// flatten is " ".join(text.split()).
func flatten(text string) string { return strings.Join(strings.FieldsFunc(text, isSpace), " ") }

// splitLines is str.splitlines: ten characters and "\r\n" end a line, and an end at the very end adds no empty one.
func splitLines(text string) []string {
	text = strings.Map(func(r rune) rune {
		switch r {
		case '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			return '\n'
		}
		return r
	}, strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// For the gates ported from Python: \s and \w for use inside [...] of a pattern, and the str methods above.
const (
	Spaces = spaces
	Word   = word
)

// IsSpace is str.isspace of one character.
func IsSpace(r rune) bool { return isSpace(r) }

// Strip is str.strip.
func Strip(text string) string { return strip(text) }

// SplitLines is str.splitlines.
func SplitLines(text string) []string { return splitLines(text) }

// Head is text[:limit], in characters.
func Head(text string, limit int) string { return head(text, limit) }

// Tail is text[-limit:], in characters.
func Tail(text string, limit int) string { return tail(text, limit) }

// head and tail are the first and the last characters of a text, at most limit.
func head(text string, limit int) string {
	limit = max(limit, 0)
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

func tail(text string, limit int) string {
	limit = max(limit, 0)
	if runes := []rune(text); len(runes) > limit {
		return string(runes[len(runes)-limit:])
	}
	return text
}

// decimal is str(int(digits)) for the decimal digits of any script, and "" for zero.
func decimal(digits string) string { return strings.TrimLeft(ASCIIDigits(digits), "0") }

// ASCIIDigits writes the decimal digits of any script as 0 to 9, as Python's int reads them.
func ASCIIDigits(text string) string {
	return strings.Map(func(r rune) rune {
		for _, block := range unicode.Nd.R16 {
			if rune(block.Lo) <= r && r <= rune(block.Hi) {
				return '0' + (r-rune(block.Lo))%10
			}
		}
		for _, block := range unicode.Nd.R32 {
			if rune(block.Lo) <= r && r <= rune(block.Hi) {
				return '0' + (r-rune(block.Lo))%10
			}
		}
		return r
	}, text)
}
