// The scan: edits to existing tests and to test runner configuration.
package testprotection

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

var (
	testFiles = compile(
		`(^|/)tests?/`,
		`(^|/)Tests/`,
		`(^|/)__tests__/`,
		`(^|/)Assets/Tests/`,
		`_test\.go$`,
		`_test\.py$`,
		`(^|/)test_[^/]*\.py$`,
		`\.(spec|test)\.(ts|tsx|js|jsx|mjs|cjs)$`,
		`Tests?\.(swift|cs|kt|java)$`,
	)
	runnerFiles = compile(
		`(^|/)(pytest|tox)\.ini$`,
		`(^|/)conftest\.py$`,
		`(^|/)(jest|vitest)\.config\.[a-z]+$`,
		`(^|/)Makefile$`,
	)
)

func compile(patterns ...string) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, len(patterns))
	for index, pattern := range patterns {
		compiled[index] = regexp.MustCompile(pattern)
	}
	return compiled
}

func matchesAny(patterns []*regexp.Regexp, path string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(path) {
			return true
		}
	}
	return false
}

// Finding is an edit that can weaken the tests. Path ends with ":line" where one line is meant.
type Finding struct{ Severity, Path, Rule, Message string }

// committedBefore ends the message of an edit that is not in the last changes. With an old origin/main it can be an edit
// that main has already. The hook shows 90 characters of a message.
const committedBefore = "; already committed (not yours? git fetch)"

// Scan is one look at a project's changes.
type Scan struct {
	Root    string // absolute, without links
	Changes gitfiles.Changes
	Config  Config

	Approved       []gate.File // edits to existing tests the owner approved
	ConfigApproved []gate.File // contents the owner approved as protected files; they also clear runner changes

	after func() (gitfiles.Tree, error) // the files after the change; Run sets it
}

// Run gives the findings and, for the edits to existing tests among them, the items the owner is asked about.
func (s Scan) Run(ctx context.Context) ([]Finding, []Item, error) {
	remove := func() {}
	defer func() { remove() }()
	s.after = sync.OnceValues(func() (tree gitfiles.Tree, err error) { // made only when a finding needs a content
		if s.Changes.Committed {
			return gitfiles.At(s.Changes.Head), nil
		}
		tree, remove, err = gitfiles.WorkingTree(ctx, s.Root)
		return tree, err
	})
	findings, requests, err := s.look(ctx)
	if err != nil || s.Changes.Committed || s.Changes.Base == "" {
		return findings, requests, err
	}
	// CI compares with the base, and edits already committed show only there. An edit of a test this branch added shows
	// only against HEAD.
	s.Changes.Base = ""
	uncommitted, items, err := s.look(ctx)
	if err != nil {
		return nil, nil, err
	}
	for index, finding := range findings {
		if !slices.Contains(uncommitted, finding) {
			findings[index].Message += committedBefore
		}
	}
	for _, finding := range uncommitted {
		if !slices.Contains(findings, finding) {
			findings = append(findings, finding)
		}
	}
	for _, item := range items { // both comparisons see the same files, so a path has one fingerprint
		if !slices.ContainsFunc(requests, func(asked Item) bool { return asked.Path == item.Path }) {
			requests = append(requests, item)
		}
	}
	return findings, requests, nil
}

// look gives the findings and requests of one comparison.
func (s Scan) look(ctx context.Context) ([]Finding, []Item, error) {
	changed, err := s.changedFiles(ctx)
	if err != nil {
		return nil, nil, err
	}
	var findings []Finding
	var requests []Item
	modified := map[string]bool{}
	for _, file := range changed {
		modified[file.new] = modified[file.new] || file.status == "M"
		weakened, err := s.weakensTest(ctx, file)
		if err != nil {
			return nil, nil, err
		}
		if weakened {
			finding, items, err := s.testEdit(ctx, file)
			if err != nil {
				return nil, nil, err
			}
			if !allApproved(items, s.Approved) {
				findings, requests = append(findings, finding), append(requests, items...)
			}
			continue
		}
		if s.protectsOldPath(file) {
			continue
		}
		finding, err := s.runnerFinding(ctx, file)
		if err != nil {
			return nil, nil, err
		}
		if finding != nil {
			findings = append(findings, *finding)
		}
	}
	skips, err := s.skipFindings(ctx, modified)
	return append(findings, skips...), requests, err
}

// protectsOldPath: the change is one of an existing test file, whether it weakens the tests or not.
func (s Scan) protectsOldPath(file change) bool {
	switch file.status {
	case "M", "D", "R":
		return s.Config.IsTest(file.old)
	}
	return false
}

func (s Scan) weakensTest(ctx context.Context, file change) (bool, error) {
	if !s.protectsOldPath(file) {
		return false, nil
	}
	switch file.status {
	case "M":
		if file.link {
			return true, nil
		}
		return s.removesLines(ctx, file.new)
	case "D":
		intact, err := s.movedIntact(ctx, file.old)
		return !intact, err
	}
	return true, nil
}

// removesLines is also true for a file whose lines git does not count, such as an image.
func (s Scan) removesLines(ctx context.Context, path string) (bool, error) {
	output, err := gitfiles.Git(ctx, s.Root, "diff", "--numstat", "--ignore-submodules=none", s.Changes.Revision(), "--", path)
	if err != nil {
		return false, err
	}
	row := strings.Split(output, "\t")
	if len(row) < 2 {
		return true, nil
	}
	removed, err := strconv.Atoi(row[1])
	return err != nil || removed > 0, nil
}

// testEdit is the finding for an edit to an existing test file, and the items the owner approves to clear it.
func (s Scan) testEdit(ctx context.Context, file change) (Finding, []Item, error) {
	finding := Finding{"high", file.old, "test-deleted", "existing test file was deleted"}
	kinds := []change{{status: "deleted", old: file.old}}
	switch file.status {
	case "R":
		finding.Rule, finding.Message = "test-renamed", "existing test file was renamed to "+file.new
		kinds = append(kinds, change{status: "added", new: file.new})
	case "M":
		finding.Rule, finding.Message = "test-modified", "existing test file has removed or changed lines"
		kinds = []change{{status: "modified", old: file.old, new: file.new}}
	}
	var items []Item
	for _, kind := range kinds {
		item, err := s.item(ctx, kind)
		if err != nil {
			return Finding{}, nil, err
		}
		items = append(items, item)
	}
	return finding, items, nil
}

// runnerFinding reports a change to what tests are built or run. It is not approvable as a test edit: it weakens the
// check itself, so only the owner's protected-file approval of this exact content clears it. A file that gives no
// finding is never read.
func (s Scan) runnerFinding(ctx context.Context, file change) (*Finding, error) {
	finding := &Finding{"high", file.new, "runner-config-changed", "test runner configuration changed"}
	found, err := false, error(nil)
	switch name := path.Base(file.new); {
	case file.status == "M" && name == "Cargo.toml":
		finding.Rule, finding.Message = "test-build-config-changed", "Cargo.toml changes which tests are built or run"
		found, err = s.differs(ctx, file, cargoTestKeys)
	case strings.Contains("AMR", file.status):
		found = matchesAny(runnerFiles, file.new)
	}
	if !found && err == nil && file.status == "M" && path.Base(file.new) == "package.json" {
		finding.Message = "package.json scripts.test changed"
		found, err = s.differs(ctx, file, packageTestScript)
	}
	if err != nil || !found {
		return nil, err
	}
	if approved, err := s.configApproved(ctx, file.new); err != nil || approved {
		return nil, err
	}
	return finding, nil
}
