// The parts of the shell lexer that read quoted text, heredoc bodies, backticks and case statements.
package main

import (
	"strings"
)

// backtick lexes `...` like $( ... ); past maxSubstitutionLevel its text is only an unknown word.
func (l *shellLexer) backtick() {
	end := l.i + 1
	for end < len(l.text) && l.text[end] != '`' {
		if l.text[end] == '\\' {
			end++
		}
		end++
	}
	if l.level < maxSubstitutionLevel {
		body := strings.ReplaceAll(l.text[l.i+1:min(end, len(l.text))], "\\`", "`")
		inner := &shellLexer{text: body, level: l.level + 1, scan: &textScan{}}
		inner.run()
		l.nested(inner)
	}
	l.inWord, l.variables = true, true
	l.i = end + 1
}

func (l *shellLexer) doubleQuoted() {
	l.inWord = true
	for l.i++; l.i < len(l.text) && l.text[l.i] != '"'; l.i++ {
		c := l.text[l.i]
		switch {
		case c == '$' && strings.HasPrefix(l.text[l.i:], "$(") && l.level < maxSubstitutionLevel:
			l.substitution()
			l.i--
			continue
		case c == '`':
			l.backtick()
			l.i--
			continue
		case c == '\\' && l.i+1 < len(l.text) && strings.IndexByte("\"\\$`", l.text[l.i+1]) >= 0:
			l.i++
			c = l.text[l.i]
		default:
			l.variables = l.variables || c == '$'
		}
		l.word.WriteByte(c)
	}
	l.i++
}

func (l *shellLexer) heredoc() {
	l.endWord()
	match := heredocPattern.FindStringSubmatch(l.text[l.i:])
	delimiter := match[2] + match[3] + match[4]
	if match[1] == "-" {
		delimiter = "\t" + delimiter
	}
	l.heredocs = append(l.heredocs, delimiter)
	l.i += len(match[0])
}

// skipHeredocs returns the index after the bodies of the pending heredocs that start at from. A body ends at a
// line that is exactly its delimiter (for <<-, after leading tabs).
func skipHeredocs(text string, from int, delimiters []string) int {
	for _, delimiter := range delimiters {
		dash := strings.HasPrefix(delimiter, "\t")
		delimiter = strings.TrimPrefix(delimiter, "\t")
		for from < len(text) {
			end := strings.IndexByte(text[from:], '\n')
			line := text[from:]
			if end >= 0 {
				line = text[from : from+end]
			}
			from += len(line) + 1
			if dash {
				line = strings.TrimLeft(line, "\t")
			}
			if line == delimiter {
				break
			}
		}
	}
	return min(from, len(text))
}

// ansiQuoted reads $'...', where a backslash escapes the quote.
func (l *shellLexer) ansiQuoted() {
	end := l.i + 2
	for end < len(l.text) && l.text[end] != '\'' {
		if l.text[end] == '\\' {
			end++
		}
		end++
	}
	l.add(l.text[l.i+2 : min(end, len(l.text))])
	l.i = end + 1
}

// caseWord follows case statements: "case WORD in" starts a pattern, "esac" ends the statement.
func (l *shellLexer) caseWord() {
	switch {
	case len(l.words) == 3 && l.words[0] == "case" && l.words[2] == "in":
		l.pattern = true
	case len(l.words) == 1 && l.words[0] == "esac":
		l.pattern = false
	}
}

// casePattern: a pattern's optional ( is skipped and its ) ends the pattern; the branch's commands follow.
func (l *shellLexer) casePattern(c byte) {
	l.i++
	if c == '(' {
		l.endWord()
		return
	}
	l.endCommand()
	l.pattern = false
}

// endBranch: ;; ;& or ;;& ends a case branch, and the next pattern follows.
func (l *shellLexer) endBranch() {
	l.endCommand()
	l.pattern = true
	l.i += 2
	if l.i < len(l.text) && l.text[l.i] == '&' {
		l.i++
	}
}
