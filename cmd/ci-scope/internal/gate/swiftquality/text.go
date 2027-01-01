// Texts and paths by the rules of Python, where a byte that is not UTF-8 is a character of its own.
package swiftquality

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

func strip(text string) string { return result.Strip(text) }

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellDisplay is a word as it is shown in a command line.
func shellDisplay(word string) string {
	if plainWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// escapeMessage keeps a message in one line of a workflow command.
func escapeMessage(message string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(message)
}

// characterSize is the length of the first character of a text that is not empty.
func characterSize(text string) int {
	_, size := utf8.DecodeRuneInString(text)
	return size
}

// characters are the code points of a text. A byte that is not UTF-8 is U+DC00 and its value, which no text holds.
func characters(text string) []rune {
	found := make([]rune, 0, len(text))
	for len(text) > 0 {
		char, size := utf8.DecodeRuneInString(text)
		if char == utf8.RuneError && size == 1 {
			char = 0xdc00 + rune(text[0])
		}
		found = append(found, char)
		text = text[size:]
	}
	return found
}

// escapeBytes writes each byte that is not UTF-8 in this format.
func escapeBytes(text, format string) string {
	if utf8.ValidString(text) {
		return text
	}
	var out strings.Builder
	for len(text) > 0 {
		char, size := utf8.DecodeRuneInString(text)
		if char == utf8.RuneError && size == 1 {
			_, _ = fmt.Fprintf(&out, format, text[0])
		} else {
			out.WriteString(text[:size])
		}
		text = text[size:]
	}
	return out.String()
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// under is the path as seen from the folder, not cleaned.
func under(folder, path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return strings.TrimSuffix(folder, "/") + "/" + path
}

// joinPath is str(Path(folder) / path): without empty and "." parts, but with "..", which a link may change.
func joinPath(folder, path string) string {
	path = under(folder, path)
	start := "/"
	if strings.HasPrefix(path, "//") && !strings.HasPrefix(path, "///") {
		start = "//"
	}
	parts := strings.Split(path, "/")
	kept := parts[:0]
	for _, part := range parts {
		if part != "" && part != "." {
			kept = append(kept, part)
		}
	}
	return start + strings.Join(kept, "/")
}

// realPath is the path without links, also when it or a part of it is not there.
func realPath(folder, path string) string {
	done, rest := "/", strings.Split(under(folder, path), "/")
	for links := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		if name == "" || name == "." {
			continue
		}
		if name == ".." {
			done = filepath.Dir(done)
			continue
		}
		next := filepath.Join(done, name)
		target, err := os.Readlink(next)
		if err != nil || links == 255 { // no link, or links that lead to each other
			done = next
			continue
		}
		links++
		if strings.HasPrefix(target, "/") {
			done = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return done
}

// relativeTo is the path seen from a folder that it is in.
func relativeTo(folder, path string) (string, bool) {
	if path == folder {
		return ".", true
	}
	return strings.CutPrefix(path, strings.TrimSuffix(folder, "/")+"/")
}
