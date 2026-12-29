// The gate: the owner's protected files as they are on the disk against what the owner saved and approved. It is a port
// of scripts/ci_policy/protected_files.py (task 260).
package protectedfiles

import (
	"context"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Gate is the check protected-files.
type Gate struct{}

// ID is the check's id.
func (Gate) ID() string { return "protected-files" }

// Run names every protected file that is neither as the owner saved it nor approved. It panics when it cannot read such a
// file or the owner's patterns, so there is no run: a git hook would let the commit through after a failed result.
func (g Gate) Run(_ context.Context, in gate.Input) result.Result {
	saved := make(map[string]*string, len(in.Baseline))
	for _, file := range in.Baseline {
		saved[file.Path] = file.Fingerprint
	}
	paths := slices.AppendSeq(protectedPaths(in.Files, in.Config["protectedFiles"].([]any)), maps.Keys(saved))
	slices.Sort(paths)
	var found []string
	for _, path := range slices.Compact(paths) {
		approved := func(fingerprint *string) bool {
			return slices.ContainsFunc(in.Approved, func(file gate.File) bool {
				return file.Path == path && same(file.Fingerprint, fingerprint)
			})
		}
		if kind := change(path, textOf(onDisk(in.Root, path)), saved[path], approved); kind != "" {
			found = append(found, kind+" "+path)
		}
	}
	if found == nil {
		return result.Result{ID: g.ID(), Status: result.Passed}
	}
	return result.Result{ID: g.ID(), Status: result.Failed, Detail: strings.Join(found, ", ")}
}

// same compares two fingerprints; nil, the one of a file that is not there, is only the same as nil.
func same(one, other *string) bool {
	if one == nil || other == nil {
		return one == other
	}
	return *one == *other
}

// protectedPaths are the files that one of the owner's patterns matches.
func protectedPaths(files []string, patterns []any) []string {
	var protected []string
	for _, pattern := range patterns {
		matches := compile(pattern.(string)).MatchString
		for _, file := range files {
			if matches(file) {
				protected = append(protected, file)
			}
		}
	}
	return protected
}

// wildcards turns a quoted pattern into a regular expression. The first pair keeps a quoted backslash whole.
var wildcards = strings.NewReplacer(`\\`, `\\`, `\*\*/`, `(?:.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`, `\?`, `[^/]`)

// compile reads a pattern of a whole path: "**/" is any folders or none, "**" any text, "*" and "?" stay in one folder.
func compile(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`^(?:` + wildcards.Replace(regexp.QuoteMeta(pattern)) + `)$`)
}

// onDisk is Python's root / path: "/" and "/." at the end and between names do not count, but only the disk knows where
// ".." leads. filepath.Join would drop a folder before it that is a link or is not there, and read another file.
func onDisk(root, path string) string {
	if strings.HasPrefix(path, "/") {
		root = ""
	}
	for name := range strings.SplitSeq(path, "/") {
		if name != "" && name != "." {
			root += "/" + name
		}
	}
	return root
}

// textOf is a file's text as Python reads it, nil for a link and for all that is no file: it counts as deleted.
func textOf(name string) *string {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		panic(err)
	}
	text := NormalizeNewlines(result.Decode(raw))
	return &text
}

// change says what happened to a file since the owner saved it: "" for nothing, or nothing the owner has not approved.
func change(path string, text, saved *string, approved func(fingerprint *string) bool) string {
	if text == nil {
		if saved == nil || approved(nil) {
			return ""
		}
		return "deleted"
	}
	fingerprint := Fingerprint(path, *text)
	switch {
	case same(saved, &fingerprint) || approved(&fingerprint):
		return ""
	case saved == nil:
		return "added"
	case isLockFile(path) && *saved == Sum(*text): // saved when lock files still counted whole
		return ""
	}
	return "modified"
}
