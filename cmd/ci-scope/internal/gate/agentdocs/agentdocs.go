// Package agentdocs keeps AGENTS.md and CLAUDE.md free of facts that change, so an agent's prompt stays the same and
// cacheable. It is a port of scripts/agent_docs_stable.py (task 270).
package agentdocs

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var rules = []struct {
	id      string
	pattern *regexp.Regexp
	message string
}{
	{
		"no-date", result.Pattern(`{<}(?:20{d}{2}-{d}{2}-{d}{2}|{d}{1,2}\.{d}{1,2}\.20{d}{2}){>}`),
		"dates go stale; link to a dated source",
	},
	{
		"no-updated-marker", result.PatternIgnoringCase(`{<}(?:last{s}+updated|updated{s}+on|as{s}+of|current(?:ly)?{s}+status){>}`),
		"'as of'/'last updated' markers make the file change on every edit",
	},
	{"no-commit-sha", result.Pattern(`{<}[0-9a-f]{40}{>}`), "commit SHAs change constantly; reference a branch or tag"},
	{
		"no-pr-number", result.PatternIgnoringCase(`{<}(?:pr|pull request|issue){s}*#{d}+{>}`),
		"PR and issue numbers belong in git history",
	},
}

// Gate is the check agent-docs-stable.
type Gate struct{}

// ID is the check's id.
func (Gate) ID() string { return "agent-docs-stable" }

// Run looks at the added lines of the agents' files in every folder.
func (g Gate) Run(_ context.Context, in gate.Input) result.Result {
	findings, err := check(in)
	return gate.Found(g.ID(), findings, err)
}

func check(in gate.Input) ([]string, error) {
	docs, added, err := in.Project.Changed(func(file gitfiles.File) bool {
		name := strings.ToLower(path.Base(file.Name))
		return name == "agents.md" || name == "claude.md"
	})
	if err != nil {
		return nil, err
	}
	var findings []string
	for file := range in.Each("docs", docs) {
		text, err := in.Project.Read(file)
		if err != nil {
			return nil, err
		}
		for _, found := range scan(text, added[file.Name].Has) {
			findings = append(findings, file.Name+":"+found)
		}
	}
	return findings, nil
}

// scan gives "<line>  <rule>  <message>" for the selected lines.
func scan(text string, selected func(line int) bool) []string {
	var findings []string
	for at, line := range result.SplitLines(text) {
		if !selected(at+1) || allowed(line) {
			continue
		}
		for _, rule := range rules {
			if rule.pattern.MatchString(line) {
				findings = append(findings, fmt.Sprintf("%d  %s  %s", at+1, rule.id, rule.message))
			}
		}
	}
	return findings
}

// allowed says whether the line has the marker "allow-volatile: <reason>"; the end of an HTML comment is no reason.
func allowed(line string) bool {
	for {
		_, after, marked := strings.Cut(line, "allow-volatile:")
		if !marked {
			return false
		}
		if reason := result.Strip(after); reason != "" && !strings.HasPrefix(reason, "-->") {
			return true
		}
		line = after
	}
}
