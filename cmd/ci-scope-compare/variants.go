// The fixture variants of --inject: what the owner approved, for a commit that would fail without it.
package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/comparekit"
)

// variant changes a repository's fixture for one commit; false when the commit has nothing to approve.
type variant func(ctx context.Context, repo *repository, base, head string) (fixture, bool, error)

var variants = map[string]variant{
	"protected-file-approved": protectedFileApproved,
	"test-edit-approved":      testEditApproved,
}

func variantNames() []string { return slices.Sorted(maps.Keys(variants)) }

// protectedFileApproved makes the first protected file differ from its baseline and approves the content it has. A
// baseline without a file of the commit gets one: a run looks at every file of the baseline.
func protectedFileApproved(ctx context.Context, repo *repository, _, head string) (fixture, bool, error) {
	saved, _ := repo.known.baseline["baseline"].(map[string]any)
	files, _ := saved["files"].([]any)
	var paths []string
	for _, item := range files {
		file, _ := item.(map[string]any)
		path, _ := file["path"].(string)
		paths = append(paths, path)
	}
	listed, err := git(ctx, repo.clone.path, "ls-tree", "-r", "-z", "--name-only", head)
	if err != nil {
		return repo.known, false, err
	}
	all := strings.Split(strings.TrimSuffix(listed, "\x00"), "\x00")
	for _, path := range slices.Concat(paths, all) {
		if !slices.Contains(all, path) {
			continue
		}
		content, err := git(ctx, repo.clone.path, "show", head+":"+path)
		if err != nil || content == "" || !utf8.ValidString(content) { // a submodule, or read by Python in another way
			continue
		}
		stale := map[string]any{"path": path, "fingerprint": strings.Repeat("0", 64)}
		changed := map[string]any{} // a project may have no baseline yet
		maps.Copy(changed, saved)
		if at := slices.Index(paths, path); at >= 0 {
			changed["files"] = slices.Concat(files[:at], []any{stale}, files[at+1:])
		} else {
			changed["files"] = slices.Concat(files, []any{stale})
		}
		approved, _ := repo.known.baseline["approved"].([]any)
		known := repo.known
		known.baseline = maps.Clone(known.baseline)
		known.baseline["baseline"] = changed
		known.baseline["approved"] = append(slices.Clone(approved), approval(path, content))
		return known, true, nil
	}
	return repo.known, false, ctx.Err()
}

// testEditApproved approves every edit of an existing file. It needs one with "test" in its path.
func testEditApproved(ctx context.Context, repo *repository, base, head string) (fixture, bool, error) {
	listed, err := git(ctx, repo.clone.path, "diff", "--name-only", "--no-renames", "--diff-filter=M", "-z", base, head)
	if err != nil {
		return repo.known, false, err
	}
	var approved []any
	tests := false
	for path := range strings.SplitSeq(strings.TrimSuffix(listed, "\x00"), "\x00") {
		if path == "" {
			continue
		}
		content, err := git(ctx, repo.clone.path, "show", head+":"+path)
		if err != nil { // a submodule has no content here
			continue
		}
		tests = tests || strings.Contains(strings.ToLower(path), "test")
		approved = append(approved, approval(path, content))
	}
	known := repo.known
	known.approved = maps.Clone(known.approved)
	known.approved["approved"] = approved
	return known, tests, nil
}

func approval(path, content string) map[string]any {
	return map[string]any{"path": path, "fingerprint": comparekit.Fingerprint(path, content)}
}
