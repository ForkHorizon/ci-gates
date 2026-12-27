// Package textforbidden finds forbidden constructs in added lines by their text, until task 292 reads the parse tree. It is
// a port of scripts/forbidden_constructs.py with its helpers in scripts/ci_policy (task 270).
package textforbidden

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const maxBytes = 1_000_000

var skippedFolders = []string{"tests", "test", "fixtures", "node_modules", "vendor", "Pods", ".build"}

// Gate is the check forbidden-constructs.
type Gate struct{}

// ID is the check's id.
func (Gate) ID() string { return "forbidden-constructs" }

// Run looks at the added lines of the languages it knows.
func (g Gate) Run(_ context.Context, in gate.Input) result.Result {
	findings, err := check(in)
	return gate.Found(g.ID(), findings, err)
}

func check(in gate.Input) ([]string, error) {
	sources, added, err := in.Project.Changed(func(file gitfiles.File) bool {
		return rules[file.Ext()] != nil && !file.Below(skippedFolders)
	})
	if err != nil {
		return nil, err
	}
	var findings []string
	for file := range in.Each("scan", sources) {
		size, err := in.Project.Size(file)
		if err != nil {
			return nil, err
		}
		if size > maxBytes {
			findings = append(findings, file.Name+":1  file-too-large  file is too large to scan")
			continue
		}
		text, err := in.Project.Read(file)
		if err != nil {
			return nil, err
		}
		for _, found := range scan(text, gitfiles.Ext(file.Name), added[file.Name].Has) {
			findings = append(findings, file.Name+":"+found)
		}
	}
	return findings, nil
}

// source is one file, by lines.
type source struct {
	lines, code, comments []string
	selected              []bool // by line number, counted from 1
	findings              []string
	reported              map[string]bool
}

// scan gives "<line>  <rule>  <message>" for the selected lines, each finding once.
func scan(text, extension string, selected func(line int) bool) []string {
	s := source{lines: result.SplitLines(text), reported: map[string]bool{}}
	s.code, s.comments = splitComments(s.lines, extension)
	s.selected = make([]bool, len(s.lines)+1)
	for number := range s.selected {
		s.selected[number] = selected(number)
	}
	if extension == ".rs" {
		s.joinAttributes()
	}
	for number := 1; number <= len(s.lines); number++ {
		if !s.selected[number] {
			continue
		}
		if name, reason, found := markerIn(s.comments[number-1]); found && reason == "" {
			s.report(number, "invalid-suppression", "allow-"+name+" needs a reason")
		}
		for _, rule := range rules[extension] {
			if (rule.pattern.MatchString(s.lines[number-1]) || s.emptyBlock(number, rule.id)) && !s.allowed(number, rule.id) {
				s.report(number, rule.id, rule.message)
			}
		}
	}
	return s.findings
}

func (s *source) report(line int, rule, message string) {
	if found := fmt.Sprintf("%d  %s  %s", line, rule, message); !s.reported[found] {
		s.reported[found] = true
		s.findings = append(s.findings, found)
	}
}

func markerIn(comment string) (rule, reason string, found bool) {
	if match := marker.FindStringSubmatch(comment); match != nil {
		return match[1], match[2], true
	}
	return "", "", false
}

// allowed says whether the line or the one before it has the marker "allow-<rule>: <reason>".
func (s *source) allowed(number int, rule string) bool {
	for line := number; line >= max(1, number-1); line-- {
		if name, reason, found := markerIn(s.comments[line-1]); found && name == rule {
			if reason != "" {
				return true
			}
			s.report(line, "invalid-suppression", "allow-"+rule+" needs a reason")
		}
	}
	return false
}

// emptyBlock says whether the line opens or closes an empty catch or except block of several lines.
func (s *source) emptyBlock(number int, rule string) bool {
	line := result.Strip(s.code[number-1])
	switch rule {
	case emptyCatch:
		if openCatch.MatchString(line) {
			return result.Strip(s.next(number)) == "}"
		}
		return line == "}" && openCatch.MatchString(result.Strip(s.previous(number)))
	case emptyPass:
		if exceptAlone.MatchString(line) {
			return line != "except:" && result.Strip(s.next(number)) == "pass"
		}
		if !passAlone.MatchString(line) {
			return false
		}
		before := s.previous(number)
		header := result.Strip(before)
		// A bare except is reported on its own line, if that line is new.
		return (header != "except:" || !s.selected[number-1]) && exceptAlone.MatchString(header) && indent(s.code[number-1]) > indent(before)
	}
	return false
}

// next is the nearest line of code after this one, previous the one before it; "" when there is none.
func (s *source) next(number int) string {
	for _, line := range s.code[number:] {
		if isCode(line) {
			return line
		}
	}
	return ""
}

func (s *source) previous(number int) string {
	for at := number - 2; at >= 0; at-- {
		if isCode(s.code[at]) {
			return s.code[at]
		}
	}
	return ""
}

func isCode(line string) bool {
	line = result.Strip(line)
	return line != "" && !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "//")
}

func indent(line string) int {
	return utf8.RuneCountInString(line) - utf8.RuneCountInString(strings.TrimLeftFunc(line, result.IsSpace))
}
