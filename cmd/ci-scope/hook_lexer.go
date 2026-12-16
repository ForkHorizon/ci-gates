// Splits shell text into simple commands of words, as data: quotes, heredocs, comments, subshells and $(...).
package main

import (
	"regexp"
	"strings"
)

// shellLexer splits shell text into simple commands of unquoted words. It never runs anything: words are data.
type shellLexer struct {
	text      string
	i         int
	word      strings.Builder
	inWord    bool
	words     []string
	commands  [][]string
	heredocs  []string // delimiters; a leading tab marks <<- (leading tabs of the closing line are ignored)
	variables bool
	inner     bool      // lexing the inside of $( ... ): stops at its closing parenthesis
	level     int       // nesting of $( ... ); past maxSubstitutionLevel the text is an opaque word
	scan      *textScan // shared with the $( ... ) lexers over the same text: positions only move forward
	depth     int
	closed    bool
	dropNext  bool // the next word is the target of a redirection
	pattern   bool // in a case pattern: its ) ends the pattern, not a subshell
	// background is true when a command was sent to the background with a single &.
	background bool
}

// textScan caches the next "))" and the next command separator (len(text): none), so a command full of (( or
// of nested $( ... ) is scanned once.
type textScan struct{ closeAt, sepAt int }

const maxSubstitutionLevel = 16

var heredocPattern = regexp.MustCompile(`^<<(-?)[ \t]*(?:'([^'\n]*)'|"([^"\n]*)"|\\?([A-Za-z0-9_.-]+))`)

// shellCommands returns the simple commands of text; && || ; | & newlines separate them, ( and ) are commands of
// their own, heredoc bodies and comments are skipped, the commands inside $(...) are listed in parentheses, and a
// word that used $ or a backtick is replaced by "" (its value is unknown).
func shellCommands(text string) ([][]string, bool) {
	l := &shellLexer{text: text, scan: &textScan{}}
	l.run()
	return l.commands, l.background
}

func (l *shellLexer) run() {
	for l.i < len(l.text) && !l.closed {
		l.step()
	}
	l.endCommand()
}

func (l *shellLexer) step() {
	if l.special() {
		return
	}
	c := l.text[l.i]
	switch {
	case c == '\\':
		if l.i+1 < len(l.text) && l.text[l.i+1] != '\n' {
			l.add(l.text[l.i+1 : l.i+2])
		}
		l.i += 2
	case c == '\'':
		end := strings.IndexByte(l.text[l.i+1:], '\'')
		if end < 0 {
			end = len(l.text) - l.i - 1
		}
		l.add(l.text[l.i+1 : l.i+1+end])
		l.i += end + 2
	case c == '"':
		l.doubleQuoted()
	case c == '#' && !l.inWord:
		for l.i < len(l.text) && l.text[l.i] != '\n' {
			l.i++
		}
	case c == '\n':
		l.endCommand()
		l.i = skipHeredocs(l.text, l.i+1, l.heredocs)
		l.heredocs = nil
	case c == '<' && heredocPattern.MatchString(l.text[l.i:]):
		l.heredoc()
	case c == '(' || c == ')':
		l.parenthesis(c)
	case c == '&' && !strings.HasPrefix(l.text[l.i:], "&&") && (l.i == 0 || l.text[l.i-1] != '&' && l.text[l.i-1] != '|'):
		l.background = true
		l.endCommand()
		l.i++
	case strings.IndexByte(";&|", c) >= 0:
		l.endCommand()
		l.i++
	case c == ' ' || c == '\t' || c == '\r':
		l.endWord()
		l.i++
	default:
		l.add(string(c))
		l.i++
	}
}

var assignmentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

var redirectPattern = regexp.MustCompile(`^(?:&>>?|[<>]{1,2}[&|]?)(?:[0-9]+-?|-)?`)

// special handles what has to be seen before single characters: arithmetic, $( ), backticks, here-strings and
// redirections (dropped with their target, so they never look like arguments).
func (l *shellLexer) special() bool {
	rest := l.text[l.i:]
	switch {
	case (strings.HasPrefix(rest, "((") || strings.HasPrefix(rest, "$((")) && l.arithmeticEnd() >= 0:
		end := l.arithmeticEnd()
		if rest[0] == '$' {
			l.inWord, l.variables = true, true
		} else {
			l.endCommand()
		}
		l.i += end + 2
	case strings.HasPrefix(rest, "$(") && l.level < maxSubstitutionLevel:
		l.substitution()
	case rest[0] == '`':
		l.backtick()
	case strings.HasPrefix(rest, "$'"):
		l.ansiQuoted()
	case l.pattern && (rest[0] == '(' || rest[0] == ')'):
		l.casePattern(rest[0])
	case strings.HasPrefix(rest, ";;") || strings.HasPrefix(rest, ";&"): // only valid in a case
		l.endBranch()
	case strings.HasPrefix(rest, "<(") || strings.HasPrefix(rest, ">("):
		l.endWord() // process substitution: the ( that follows is a subshell, not a redirection target
		l.i++
	case strings.HasPrefix(rest, "<<<"):
		l.endWord()
		l.i += 3
	case heredocPattern.MatchString(rest):
		return false
	case redirectPattern.MatchString(rest) && (rest[0] != '&' || strings.HasPrefix(rest, "&>")):
		l.redirect(redirectPattern.FindString(rest))
	default:
		return false
	}
	return true
}

// arithmeticEnd is the index, from i, of the )) that closes (( or $(( on the same line, or -1 when the text up to
// it holds a command separator: then it is a nested subshell, as in ((cd r && git push) || true). Both positions
// are cached and only move forward, so a command full of (( stays linear.
func (l *shellLexer) arithmeticEnd() int {
	c := l.scan
	if c.closeAt <= l.i {
		c.closeAt = indexFrom(l.text, l.i, func(rest string) int { return strings.Index(rest, "))") })
	}
	if c.sepAt <= l.i {
		c.sepAt = indexFrom(l.text, l.i, func(rest string) int { return strings.IndexAny(rest, "\n;&|`") })
	}
	if c.closeAt == len(l.text) || c.sepAt < c.closeAt {
		return -1
	}
	return c.closeAt - l.i
}

// indexFrom is find's match in text[from:] as an index of text, or len(text) when there is none.
func indexFrom(text string, from int, find func(string) int) int {
	if at := find(text[from:]); at >= 0 {
		return from + at
	}
	return len(text)
}

// redirect drops a redirection: a file descriptor written just before it, and its target unless it duplicates one.
func (l *shellLexer) redirect(operator string) {
	if l.inWord && strings.Trim(l.word.String(), "0123456789") == "" && !l.variables {
		l.word.Reset()
		l.inWord = false
	}
	l.endWord()
	l.i += len(operator)
	last := operator[len(operator)-1]
	l.dropNext = last != '-' && (last < '0' || last > '9')
}

// parenthesis makes a subshell its own command, so the matcher can undo a cd made inside it.
func (l *shellLexer) parenthesis(c byte) {
	l.endCommand()
	l.i++
	if c == ')' && l.inner && l.depth == 0 {
		l.closed = true
		return
	}
	if c == '(' {
		l.depth++
	} else {
		l.depth--
	}
	l.commands = append(l.commands, []string{string(c)})
}

// substitution lexes $( ... ) as commands of its own (a push inside it still runs); the word's value is unknown.
func (l *shellLexer) substitution() {
	inner := &shellLexer{text: l.text, i: l.i + 2, inner: true, level: l.level + 1, scan: l.scan}
	inner.run()
	l.nested(inner)
	l.i = inner.i
}

// nested lists the commands of a substitution in parentheses (a cd inside it stays inside) and makes the word
// that holds it unknown.
func (l *shellLexer) nested(inner *shellLexer) {
	l.commands = append(l.commands, []string{"("})
	l.commands = append(l.commands, inner.commands...)
	l.commands = append(l.commands, []string{")"})
	l.background = l.background || inner.background
	l.inWord, l.variables = true, true
}

func (l *shellLexer) add(text string) {
	l.word.WriteString(text)
	l.inWord = true
}

func (l *shellLexer) endWord() {
	if !l.inWord {
		return
	}
	word := l.word.String()
	if l.variables || strings.Contains(word, "$") {
		word = assignmentPattern.FindString(word) // NAME=$value: still an assignment, its value unknown
	}
	if l.dropNext {
		l.dropNext = false
	} else {
		l.words = append(l.words, word)
		l.caseWord()
	}
	l.word.Reset()
	l.inWord, l.variables = false, false
}

func (l *shellLexer) endCommand() {
	l.endWord()
	if len(l.words) > 0 {
		l.commands = append(l.commands, l.words)
	}
	l.words = nil
}
