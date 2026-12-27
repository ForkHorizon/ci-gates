// Text rules of Python's str type and re module, where Go's differ: the output must equal the Python run path's.
package result

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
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

var pythonClasses = strings.NewReplacer(
	"{s}", space, "{S}", notSpace, "{d}", digit, "{w}", "(?-i:["+word+"])", "{W}", word,
	"{<}", "(?-i:^|[^"+word+"])", "{>}", "(?-i:$|[^"+word+"])", // with (?i) Go counts U+0345 as a letter
)

// Pattern compiles a pattern of Python's re module for a search in one line, where Go's \s, \w, \d and \b know ASCII only:
// {s}, {S}, {d} and {w} are Python's classes, {W} is \w inside [...], and {<} and {>} are the \b before and after a word.
// These two take the character beside the word into the match.
func Pattern(text string) *regexp.Regexp { return regexp.MustCompile(pythonClasses.Replace(text)) }

// PatternIgnoringCase is Pattern with re.IGNORECASE, which also folds two letters into i that Go keeps apart.
func PatternIgnoringCase(text string) *regexp.Regexp {
	return Pattern("(?i)" + strings.ReplaceAll(text, "i", "[iıİ]"))
}

// IsSpace is str.isspace of one character.
func IsSpace(r rune) bool { return isSpace(r) }

// Strip is str.strip.
func Strip(text string) string { return strip(text) }

// SplitLines is str.splitlines.
func SplitLines(text string) []string { return splitLines(text) }

// Decode is bytes.decode("utf-8", errors="replace"): one U+FFFD for each broken character, not for each of its bytes.
func Decode(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			for size < len(data) && !utf8.FullRune(data[:size+1]) {
				size++
			}
		}
		out.WriteRune(r)
		data = data[size:]
	}
	return out.String()
}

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
