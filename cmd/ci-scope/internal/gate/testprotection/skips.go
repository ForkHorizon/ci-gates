// Skip markers and early exits added to tests.
package testprotection

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var (
	// Focus and expected-failure forms skip every other test or let a broken one pass just the same.
	skipMarker = regexp.MustCompile(`\.skip\(|\b(?:xit|xdescribe|xtest)\(|@Disabled\b` + // allow-skip: the rule's own pattern
		`|\bt\.Skip(?:Now|f)?\(|pytest\.mark\.skip|@unittest\.skip|XCTSkip\b` + // allow-skip: the rule's own pattern
		`|#\[ignore\b|#\[cfg\(any\(\)\)\]` +
		`|\.(?:only|todo|skipIf|disabled)\(|\bxfail\b|\bskipTest\(|\bSkipTest\b|[\[,]` + space + `*Ignore\b`) // allow-skip: the rule's own pattern
	earlyExit = regexp.MustCompile(`^` + space + `*(?:return;?|(?:sys|process)\.exit\(.*)` + space + `*$`)
	control   = regexp.MustCompile(`^` + space + `*\}?` + space +
		`*(?:if|elif|else|for|while|switch|case|default|catch|except|try|finally|with|do)` + wordEnd)
	function  = regexp.MustCompile(`\b(?:def|func|function)\b|=>`)
	allowSkip = regexp.MustCompile(`allow-skip:` + space + `*[^` + result.Spaces + `]`)
)

// skipFindings reports skip markers added to test files, and early exits added to the body of a test in a file that
// was already there.
func (s Scan) skipFindings(ctx context.Context, added []gitfiles.Added, changed []change) ([]Finding, error) {
	modified := map[string]bool{}
	for _, file := range changed {
		modified[file.new] = modified[file.new] || file.status == "M"
	}
	var findings []Finding
	for _, file := range added {
		if len(file.Lines) == 0 {
			continue
		}
		content := file.Text
		if content == "" { // the text git counted the lines of; the file on disk can have another encoding
			var err error
			if content, err = s.now(ctx, file.Path); err != nil {
				return nil, err
			}
		}
		lines, first := split(content)
		for _, number := range file.Lines {
			for index := first[min(number, len(first))-1]; index < first[min(number, len(first)-1)]; index++ {
				if rule, message := addedSkip(lines, index, modified[file.Path]); rule != "" {
					findings = append(findings, Finding{"medium", fmt.Sprintf("%s:%d", file.Path, number), rule, message})
					break
				}
			}
		}
	}
	return findings, nil
}

// split gives the lines of a file as its reader sees them, and where each line of git starts in them, with one more start
// for the end: only "\n" ends a line of git, so an allow-skip behind a "\r" is on another line than the marker.
func split(content string) (lines []string, first []int) {
	for _, line := range gitfiles.Lines(content) {
		first = append(first, len(lines))
		lines = append(lines, result.SplitLines(line+"\n")...)
	}
	return lines, append(first, len(lines))
}

// addedSkip is the rule and the message for an added line, "" for a line that stops no test.
func addedSkip(lines []string, index int, modified bool) (rule, message string) {
	switch {
	case allowSkip.MatchString(lines[index]):
		return "", ""
	case skipMarker.MatchString(lines[index]):
		return "test-skip-added", "a skip marker was added to a test"
	case modified && exitsTestBody(lines, index):
		return "test-early-exit-added", "an early exit was added to an existing test"
	}
	return "", ""
}

// exitsTestBody: a bare return, sys.exit( or process.exit( whose enclosing block is a function, not an if or a loop,
// skips the rest of the test without removing a line.
func exitsTestBody(lines []string, index int) bool {
	if !earlyExit.MatchString(lines[index]) {
		return false
	}
	indent := indentation(lines[index])
	// ponytail: indentation finds the enclosing block; a multi-line signature or one-line `if x: return` is missed.
	for index--; index >= 0; index-- {
		if line := lines[index]; result.Strip(line) != "" && indentation(line) < indent {
			return !control.MatchString(line) && function.MatchString(line)
		}
	}
	return false
}

func indentation(line string) int {
	return utf8.RuneCountInString(line) - utf8.RuneCountInString(strings.TrimLeftFunc(line, result.IsSpace))
}
