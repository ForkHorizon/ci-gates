// A small TOML reader that picks out the settings deciding which lint rules apply, however they are written. It
// mirrors CI-Scope-Web toml-scope.ts and scripts/ci_policy/toml_scope.py.
package protectedfiles

import (
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

type tomlScan struct {
	content    []rune
	index      int
	text       []rune
	quote      string // the open quote: one or three characters, "" outside a string
	depth      int
	statements []string
}

func (s *tomlScan) startsWith(text string) bool {
	runes := []rune(text)
	return s.index+len(runes) <= len(s.content) && slices.Equal(s.content[s.index:s.index+len(runes)], runes)
}

func (s *tomlScan) take(count int) {
	end := min(s.index+count, len(s.content))
	s.text = append(s.text, s.content[s.index:end]...)
	s.index = end
}

func (s *tomlScan) inQuote() {
	char := string(s.content[s.index])
	switch {
	case len(s.quote) == 3 && !s.startsWith(s.quote):
		s.take(1)
	case len(s.quote) == 3:
		s.quote = ""
		s.take(3)
	case char == `\` && s.quote == `"`:
		s.take(2)
	default:
		if char == s.quote {
			s.quote = ""
		}
		s.take(1)
	}
}

func (s *tomlScan) openQuote() {
	s.quote = string(s.content[s.index])
	if triple := strings.Repeat(s.quote, 3); s.startsWith(triple) {
		s.quote = triple
	}
	s.take(len(s.quote))
}

func (s *tomlScan) endStatement() {
	if statement := result.Strip(string(s.text)); statement != "" {
		s.statements = append(s.statements, statement)
	}
	s.text, s.depth = nil, 0
}

func (s *tomlScan) step() {
	char := s.content[s.index]
	switch {
	case s.quote != "":
		s.inQuote()
	case char == '"' || char == '\'':
		s.openQuote()
	case char == '#':
		for s.index < len(s.content) && s.content[s.index] != '\n' {
			s.index++
		}
	case char == '\n' && s.depth <= 0:
		s.endStatement()
		s.index++
	case char == '\n':
		s.text = append(s.text, ' ')
		s.index++
	case char == '\r':
		s.index++
	case result.IsSpace(char):
		if len(s.text) > 0 && s.text[len(s.text)-1] != ' ' {
			s.text = append(s.text, ' ')
		}
		s.index++
	default:
		switch char {
		case '[', '{':
			s.depth++
		case ']', '}':
			s.depth--
		}
		s.take(1)
	}
}

// tomlStatements drops comments, collapses whitespace outside strings and joins values of several lines.
func tomlStatements(content string) []string {
	scan := tomlScan{content: []rune(content)}
	for scan.index < len(scan.content) {
		scan.step()
	}
	scan.endStatement()
	return scan.statements
}

// dottedParts splits a dotted key such as workspace.lints."rust".dead_code and unquotes its quoted parts.
func dottedParts(text string) []string {
	var parts []string
	var current strings.Builder
	quote := rune(0)
	for _, char := range result.Strip(text) {
		switch {
		case quote != 0 && char == quote:
			quote = 0
		case quote != 0:
			current.WriteRune(char)
		case char == '"' || char == '\'':
			quote = char
		case char == '.':
			parts = append(parts, result.Strip(current.String()))
			current.Reset()
		default:
			current.WriteRune(char)
		}
	}
	return append(parts, result.Strip(current.String()))
}

func splitAtEquals(statement string) (key, value string, found bool) {
	quote := rune(0)
	for index, char := range statement {
		switch {
		case quote != 0 && char == quote:
			quote = 0
		case quote != 0:
		case char == '"' || char == '\'':
			quote = char
		case char == '=':
			return statement[:index], result.Strip(statement[index+1:]), true
		}
	}
	return "", "", false
}

// tomlScope is every setting whose full path is wanted, as sorted "path = value" lines.
func tomlScope(content string, wanted func(path []string) bool) string {
	var table, found []string
	for _, statement := range tomlStatements(content) {
		if header, isTable := strings.CutPrefix(statement, "["); isTable {
			header = strings.TrimPrefix(header, "[")
			table = dottedParts(strings.TrimSuffix(strings.TrimSuffix(header, "]"), "]"))
			continue
		}
		key, value, isSetting := splitAtEquals(statement)
		if path := slices.Concat(table, dottedParts(key)); isSetting && wanted(path) {
			found = append(found, strings.Join(path, ".")+" = "+value)
		}
	}
	slices.Sort(found)
	return strings.Join(found, "\n")
}

func cargoLintPath(path []string) bool {
	return path[0] == "lints" || len(path) > 1 && path[1] == "lints"
}

func pythonToolPath(path []string) bool {
	return path[0] == "tool" && len(path) > 1 && slices.Contains([]string{"ruff", "pytest", "mypy", "pyright"}, path[1])
}
