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
func (s Scan) skipFindings(ctx context.Context, modified map[string]bool) ([]Finding, error) {
	added, err := gitfiles.AddedLines(ctx, s.Root, s.Changes, s.Config.IsTest)
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for _, file := range added {
		if len(file.Lines) == 0 {
			continue
		}
		content := file.Text
		if content == "" { // the text git counted the lines of; the file on disk can have another encoding
			if content, err = s.now(ctx, file.Path); err != nil {
				return nil, err
			}
		}
		lines := gitfiles.Lines(content)
		for _, number := range file.Lines {
			if number > len(lines) || allowSkip.MatchString(lines[number-1]) {
				continue
			}
			at := fmt.Sprintf("%s:%d", file.Path, number)
			if skipMarker.MatchString(lines[number-1]) {
				findings = append(findings, Finding{"medium", at, "test-skip-added", "a skip marker was added to a test"})
			} else if modified[file.Path] && exitsTestBody(lines, number-1) {
				findings = append(findings, Finding{"medium", at, "test-early-exit-added", "an early exit was added to an existing test"})
			}
		}
	}
	return findings, nil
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
