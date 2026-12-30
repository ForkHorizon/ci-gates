// The scan: edits to existing tests and to test runner configuration.
package testprotection

import (
	"cmp"
	"context"
	"errors"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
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

// end is Python's $, which also matches before a line break that ends the text: a file name can have one.
const end = `(?:\n?$)`

func compile(patterns ...string) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, len(patterns))
	for index, pattern := range patterns {
		compiled[index] = regexp.MustCompile(strings.ReplaceAll(pattern, "$", end))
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

func (f Finding) line() string {
	return f.Path + "  " + f.Severity + "  " + f.Rule + "  " + f.Message
}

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
	if strings.HasPrefix(s.Changes.Base, "-") || strings.HasPrefix(s.Changes.Head, "-") ||
		s.Changes.Committed && (s.Changes.Base == "" || s.Changes.Head == "") {
		// git takes "" for HEAD and "-..." for an option: no edit would show
		return nil, nil, errors.New("the commits to compare are not known")
	}
	remove := func() {}
	defer func() { remove() }()
	s.after = sync.OnceValues(func() (gitfiles.Tree, error) { // made only when a finding needs a content
		if s.Changes.Committed {
			return gitfiles.At(s.Changes.Head), nil
		}
		folder, made, err := command.TempFolder("ci-scope-tree-") // it is gone after a stop too
		if err != nil {
			return gitfiles.Tree{}, err
		}
		remove = made
		return gitfiles.WorkingTree(ctx, s.Root, folder)
	})
	if s.Changes.Committed || s.Changes.Base == "" {
		return s.look(ctx)
	}
	// CI compares with the base, and edits already committed show only there. An edit of a test this branch added shows
	// only against HEAD.
	var findings, sinceBase []Finding
	var requests, baseItems []Item
	var err, baseErr error
	atHead := s
	atHead.Changes.Base = ""
	together(func() { findings, requests, err = atHead.look(ctx) }, func() { sinceBase, baseItems, baseErr = s.look(ctx) })
	if err = cmp.Or(baseErr, err); err != nil {
		return nil, nil, err
	}
	for index, finding := range sinceBase {
		if !slices.Contains(findings, finding) {
			sinceBase[index].Message += committedBefore
		}
	}
	findings = withBase(findings, sinceBase, sameEdit)
	// Both see the same files, so a path has one fingerprint. Previous is the content at HEAD.
	return findings, withBase(requests, baseItems, func(a, b Item) bool { return a.Path == b.Path }), nil
}

// together runs both at the same time, as most of a scan is waiting for git. A panic of either is one of the caller, once
// both have ended: the caller goes on after it, and removes the folder they read.
func together(aside, here func()) {
	crashed := make(chan any, 1)
	go func() {
		defer func() { crashed <- recover() }()
		aside()
	}()
	defer func() {
		if crash := <-crashed; crash != nil {
			panic(crash)
		}
	}()
	here()
}

// look gives the findings and requests of one comparison.
func (s Scan) look(ctx context.Context) ([]Finding, []Item, error) {
	var added []gitfiles.Added
	var changed []change
	var findings []Finding
	var requests []Item
	var err, addedErr error
	together(func() { added, addedErr = gitfiles.AddedLines(ctx, s.Root, s.Changes, s.Config.IsTest) }, func() {
		if changed, err = s.changedFiles(ctx); err == nil {
			findings, requests, err = s.editFindings(ctx, changed)
		}
	})
	if err = cmp.Or(err, addedErr); err != nil {
		return nil, nil, err
	}
	skips, err := s.skipFindings(ctx, added, changed)
	if err != nil {
		return nil, nil, err
	}
	return append(findings, skips...), requests, nil
}

// editFindings are the edits to tests and to what runs them, and the requests for the tests.
func (s Scan) editFindings(ctx context.Context, changed []change) ([]Finding, []Item, error) {
	var findings []Finding
	var requests []Item
	for _, file := range changed {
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
	return findings, requests, nil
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
