// Texts as Python handles them: shlex, pathlib's paths, and what its utf-8 codec accepts and says.
package agenthooks

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// shellQuote is Python's shlex.quote.
func shellQuote(text string) string {
	safe := func(char rune) bool {
		return char < utf8.RuneSelf && (unicode.IsLetter(char) || unicode.IsDigit(char) || strings.ContainsRune("%+,-./:=@_", char))
	}
	if text != "" && !strings.ContainsFunc(text, func(char rune) bool { return !safe(char) }) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'"'"'`) + "'"
}

// splitWords is Python's shlex.split; where that raises (an open quote, a backslash at the
// end) there are no words and ok is false.
func splitWords(command string) (words []string, ok bool) {
	var word []byte
	started := false // a word of no characters counts when it was quoted
	for i := 0; i < len(command); i++ {
		switch char := command[i]; char {
		case ' ', '\t', '\r', '\n':
			if started {
				words = append(words, string(word))
			}
			word, started = nil, false
			continue
		case '\'', '"':
			inside, length := quoted(command[i:])
			if length == 0 {
				return nil, false
			}
			word = append(word, inside...)
			i += length - 1
		case '\\':
			if i++; i == len(command) {
				return nil, false
			}
			word = append(word, command[i])
		default:
			word = append(word, char)
		}
		started = true
	}
	if started {
		words = append(words, string(word))
	}
	return words, true
}

// quoted reads the quoted text that text starts with; length counts both quotes, and is 0 when the quote never ends.
// Inside double quotes a backslash escapes only a double quote and itself.
func quoted(text string) (inside []byte, length int) {
	quote := text[0]
	for i := 1; i < len(text); i++ {
		if text[i] == quote {
			return inside, i + 1
		}
		if quote == '"' && text[i] == '\\' && i+1 < len(text) && (text[i+1] == '"' || text[i+1] == '\\') {
			i++
		}
		inside = append(inside, text[i])
	}
	return nil, 0
}

// cleanPath writes a path as str(Path(path)): no "." parts and no doubled slashes, but ".." stays.
func cleanPath(path string) string {
	parts := slices.DeleteFunc(strings.Split(path, "/"), func(part string) bool { return part == "" || part == "." })
	text := strings.Join(parts, "/")
	if strings.HasPrefix(path, "/") {
		return "/" + text
	}
	if text == "" {
		return "."
	}
	return text
}

// join is Path(folder) / path.
func join(folder, path string) string {
	if strings.HasPrefix(path, "/") {
		return cleanPath(path)
	}
	return cleanPath(folder + "/" + path)
}

func baseName(path string) string {
	path = cleanPath(path)
	return path[strings.LastIndex(path, "/")+1:]
}

func parent(path string) string {
	return path[:max(strings.LastIndex(path, "/"), 1)]
}

// linkTarget is the file a symlink leads to, so that the target changes and the link stays; else path itself.
func linkTarget(path string) string {
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return path
	}
	return resolve(path)
}

// resolve is Path.resolve() of an absolute path: it follows what exists and keeps the rest; a symlink that leads back
// to itself stays as it is.
func resolve(path string) string {
	type state struct {
		target string
		done   bool
	}
	seen := map[string]state{}
	var follow func(from, path string) string
	follow = func(from, path string) string {
		if strings.HasPrefix(path, "/") {
			from = "/"
		}
		for _, name := range strings.Split(path, "/") {
			switch name {
			case "", ".":
				continue
			case "..":
				from = parent(from)
				continue
			}
			next := strings.TrimSuffix(from, "/") + "/" + name
			target, err := os.Readlink(next)
			known, again := seen[next]
			switch {
			case err != nil || again && !known.done:
				from = next
			case again:
				from = known.target
			default:
				seen[next] = state{}
				from = follow(from, target)
				seen[next] = state{from, true}
			}
		}
		return from
	}
	return follow("/", path)
}

// appendRune appends a character, also half of a surrogate pair, which UTF-8 itself does not allow.
func appendRune(out []byte, char rune) []byte {
	if char >= 0xD800 && char <= 0xDFFF {
		return append(out, 0xED, byte(0x80|char>>6&0x3F), byte(0x80|char&0x3F))
	}
	return utf8.AppendRune(out, char)
}

// surrogateEscape is how Python reads a path that is no UTF-8: each wrong byte as half of a surrogate pair.
func surrogateEscape(path string) string {
	var out []byte
	for i := 0; i < len(path); {
		char, size := utf8.DecodeRuneInString(path[i:])
		if char == utf8.RuneError && size == 1 {
			char = 0xDC00 + rune(path[i])
		}
		out = appendRune(out, char)
		i += size
	}
	return string(out)
}

// checkEncodable fails on half of a surrogate pair, with the text of Python's UnicodeEncodeError.
func checkEncodable(text string) error {
	var half []rune
	start, position := 0, 0
	for i := 0; i < len(text); position++ {
		_, size := utf8.DecodeRuneInString(text[i:])
		if size == 1 && text[i] == 0xED {
			if half = append(half, 0xD000|rune(text[i+1]&0x3F)<<6|rune(text[i+2]&0x3F)); len(half) == 1 {
				start = position
			}
			i += 3
			continue
		}
		if half != nil {
			break
		}
		i += size
	}
	switch len(half) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf(`'utf-8' codec can't encode character '\u%x' in position %d: surrogates not allowed`, half[0], start)
	}
	return fmt.Errorf("'utf-8' codec can't encode characters in position %d-%d: surrogates not allowed", start, start+len(half)-1)
}

// checkUTF8 fails on the first wrong byte, with the text of Python's UnicodeDecodeError.
func checkUTF8(data []byte) error {
	if utf8.Valid(data) {
		return nil
	}
	at := 0
	for {
		_, size := utf8.DecodeRune(data[at:])
		if size == 1 && data[at] >= utf8.RuneSelf {
			break
		}
		at += size
	}
	// the longest start of a character: its bytes are wrong together
	length, rest := 1, data[at:]
	for length < len(rest) && length < 4 && startsCharacter(rest[:length+1]) {
		length++
	}
	reason := "invalid continuation byte"
	switch {
	case !startsCharacter(rest[:1]):
		reason = "invalid start byte"
	case length == len(rest):
		reason = "unexpected end of data"
	}
	if length == 1 {
		return fmt.Errorf("'utf-8' codec can't decode byte 0x%02x in position %d: %s", data[at], at, reason)
	}
	return fmt.Errorf("'utf-8' codec can't decode bytes in position %d-%d: %s", at, at+length-1, reason)
}

// startsCharacter reports whether some bytes after these make a character: utf8 then asks for more.
func startsCharacter(data []byte) bool { return !utf8.FullRune(data) }

// quoteName is Python's repr of a file name.
func quoteName(name string) string {
	quote := "'"
	if strings.Contains(name, "'") && !strings.Contains(name, `"`) {
		quote = `"`
	}
	var out []byte
	for _, char := range name {
		switch {
		case string(char) == quote || char == '\\':
			out = append(out, `\`+string(char)...)
		case strings.ContainsRune("\n\r\t", char):
			out = append(out, strings.Trim(strconv.QuoteRune(char), "'")...)
		case unicode.IsPrint(char):
			out = utf8.AppendRune(out, char)
		case char < 0x100:
			out = fmt.Appendf(out, `\x%02x`, char)
		case char < 0x10000:
			out = fmt.Appendf(out, `\u%04x`, char)
		default:
			out = fmt.Appendf(out, `\U%08x`, char)
		}
	}
	return quote + string(out) + quote
}
