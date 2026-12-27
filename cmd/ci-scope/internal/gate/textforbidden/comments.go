// Tells comments from code, so that a marker in a string is none, and joins Rust attributes of several lines.
package textforbidden

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// splitter is where the text stands: in a string, a raw Swift regex, a block comment or none of them. A string goes on
// in the next line whatever its quotes are.
type splitter struct {
	extension  string
	quote      string // the end of the string: its quotes, and for a raw Swift string the hashes
	raw        bool   // a string with hashes
	regex      string // the end of the regex
	blockDepth int
}

// splitComments gives the code and the comments of each line.
func splitComments(lines []string, extension string) (code, comments []string) {
	s := splitter{extension: extension}
	for _, line := range lines {
		var codeText, commentText strings.Builder
		for at := 0; at < len(line); {
			piece, comment, skip := s.next(line, at)
			if comment {
				commentText.WriteString(piece)
			} else {
				codeText.WriteString(piece)
			}
			at += len(piece) + skip
		}
		code, comments = append(code, codeText.String()), append(comments, commentText.String())
	}
	return code, comments
}

// next is the piece of the line at this place, whether it is a comment, and how much after it belongs to neither.
func (s *splitter) next(line string, at int) (piece string, comment bool, skip int) {
	rest := line[at:]
	switch {
	case s.regex != "":
		return s.inside(rest, &s.regex, false), false, 0
	case s.blockDepth > 0:
		return s.inBlock(rest), true, 0
	case s.quote != "":
		return s.inside(rest, &s.quote, !s.raw), false, 0
	case strings.ContainsRune("'\"`", rune(rest[0])):
		return s.openString(line, at), false, 0
	case s.extension == ".swift" && rest[0] == '#':
		return s.openRegex(rest), false, 0
	case strings.HasPrefix(rest, "/*"):
		s.blockDepth = 1
		return "", false, len("/*")
	case strings.HasPrefix(rest, "//") || rest[0] == '#' && slices.Contains([]string{".py", ".yml", ".yaml"}, s.extension):
		return rest, true, 0
	}
	return rest[:1], false, 0
}

// inside reads on in a string or regex up to its end. With escapes a backslash takes any character with it, else only
// the end.
func (s *splitter) inside(rest string, end *string, escapes bool) string {
	if escapes && rest[0] == '\\' {
		_, size := utf8.DecodeRuneInString(rest[1:])
		return rest[:1+size]
	}
	if escaped := `\` + *end; !escapes && strings.HasPrefix(rest, escaped) {
		return escaped
	}
	if closing := *end; strings.HasPrefix(rest, closing) {
		*end = ""
		return closing
	}
	return rest[:1]
}

func (s *splitter) inBlock(rest string) string {
	switch {
	case s.extension == ".swift" && strings.HasPrefix(rest, "/*"):
		s.blockDepth++
	case strings.HasPrefix(rest, "*/"):
		s.blockDepth--
	default:
		return rest[:1]
	}
	return rest[:2]
}

func (s *splitter) openString(line string, at int) string {
	quotes := line[at : at+1]
	if triple := strings.Repeat(quotes, 3); (s.extension == ".py" || s.extension == ".swift") && strings.HasPrefix(line[at:], triple) {
		quotes = triple
	}
	hashes := 0
	if s.extension == ".swift" {
		hashes = at - len(strings.TrimRight(line[:at], "#"))
	}
	s.quote, s.raw = quotes+strings.Repeat("#", hashes), hashes > 0
	return quotes
}

func (s *splitter) openRegex(rest string) string {
	hashes := len(rest) - len(strings.TrimLeft(rest, "#"))
	if strings.HasPrefix(rest[hashes:], "/") {
		s.regex = "/" + rest[:hashes]
		return rest[:hashes+1]
	}
	return rest[:1]
}

const maxAttributeLines = 20

// joinAttributes puts each Rust attribute of several lines on its first line, which counts as selected when any of
// them is.
func (s *source) joinAttributes() {
	lines, comments, selected := slices.Clone(s.lines), slices.Clone(s.comments), slices.Clone(s.selected)
	for at := 0; at < len(s.code); at++ {
		start := strings.Index(s.code[at], "#![")
		if start < 0 {
			start = strings.Index(s.code[at], "#[")
		}
		if start < 0 {
			continue
		}
		end := at
		for depth := brackets(s.code[at][start:]); depth > 0 && end+1 < len(s.code) && end-at < maxAttributeLines; {
			end++
			depth += brackets(s.code[end])
		}
		if end == at && brackets(s.code[at][start:]) <= 0 {
			continue
		}
		parts := make([]string, 0, end-at+1)
		for _, part := range s.code[at : end+1] {
			parts = append(parts, result.Strip(part))
		}
		lines[at], comments[at] = strings.Join(parts, " "), strings.Join(s.comments[at:end+1], " ")
		if slices.Contains(s.selected[at+1:end+2], true) {
			selected[at+1] = true
		}
		at = end
	}
	s.lines, s.comments, s.selected = lines, comments, selected
}

func brackets(code string) int { return strings.Count(code, "[") - strings.Count(code, "]") }
