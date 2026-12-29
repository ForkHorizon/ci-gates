// Where a pull request starts. A wrong base would make both sides look at the change of somebody else, so a base is only
// taken when the change is as large as GitHub says.
package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// tipOf is a commit of the base branch that the pull request has not merged: where one of its commits left the branch is the
// merge base with it. Else it is "" and the reason.
func tipOf(ctx context.Context, from *clone, one pull) (tip, reason string) {
	if one.Changed != nil && *one.Changed == 0 {
		return "", "the pull request changes no file"
	}
	last := one.Commits.Nodes[len(one.Commits.Nodes)-1].Commit.OID
	if !fullCommit.MatchString(last) || from.commit(ctx, last) == "" {
		return "", "the clone does not have the last commit of the pull request"
	}
	found := false
	branch := "refs/remotes/origin/" + one.Base
	for _, tip := range slices.Concat([]string{branch, beforeMerge(ctx, from, branch, last)}, beforeAnyMerge(ctx, from, last), []string{beforeFirst(ctx, from, one)}) {
		if tip == "" {
			continue
		}
		base, err := from.ask(ctx, "merge-base", last, tip)
		if err != nil || base == last {
			continue
		}
		if found = true; one.Changed == nil || changes(ctx, from, base, last, *one.Changed) {
			return tip, ""
		}
	}
	if found {
		return "", fmt.Sprintf("no base commit gives the %d changed files that GitHub counts", *one.Changed)
	}
	return "", "no base commit found"
}

// changes says whether so many files differ. GitHub follows most renames, but not all.
func changes(ctx context.Context, from *clone, base, head string, files int) bool {
	for _, renames := range []string{"--find-renames", "--no-renames"} {
		names, err := from.ask(ctx, "diff", "--name-only", "-z", renames, base, head)
		if err == nil && strings.Count(names, "\x00") == files {
			return true
		}
	}
	return false
}

// beforeMerge is the branch before the merge that brought the head in, "" when no merge did.
func beforeMerge(ctx context.Context, from *clone, branch, head string) string {
	line, err := from.ask(ctx, "rev-list", "--first-parent", branch)
	if err != nil {
		return ""
	}
	after, err := from.ask(ctx, "rev-list", "--ancestry-path", head+".."+branch)
	if err != nil {
		return ""
	}
	own := strings.Fields(line) // newest first
	if slices.Contains(own, head) {
		return ""
	}
	has := map[string]bool{}
	for _, commit := range strings.Fields(after) {
		has[commit] = true
	}
	for _, commit := range slices.Backward(own) {
		if has[commit] {
			return commit + "^1"
		}
	}
	return ""
}

// beforeAnyMerge looks for a merge of that very head in everything the clone has: the base branch may be gone.
func beforeAnyMerge(ctx context.Context, from *clone, head string) []string {
	from.mergesOnce.Do(func() {
		from.merges = map[string][]string{}
		list, _ := from.ask(context.WithoutCancel(ctx), "rev-list", "--all", "--merges", "--parents")
		for line := range strings.Lines(list) {
			if commits := strings.Fields(line); len(commits) > 2 {
				for _, merged := range commits[2:] {
					from.merges[merged] = append(from.merges[merged], commits[1])
				}
			}
		}
	})
	return from.merges[head]
}

// beforeFirst is the parent of the pull request's first commit, "" when that is a guess: the history may name only the last
// commits, the head may not have that one, and without GitHub's count nothing shows that a pull request with merges also has files of the base branch.
func beforeFirst(ctx context.Context, from *clone, one pull) string {
	nodes := one.Commits.Nodes
	first, last := nodes[0].Commit.OID, nodes[len(nodes)-1].Commit.OID
	if len(nodes) < one.Commits.Total || !fullCommit.MatchString(first) || from.commit(ctx, first+"^") == "" {
		return ""
	}
	if _, err := from.ask(ctx, "merge-base", "--is-ancestor", first, last); err != nil {
		return ""
	}
	if one.Changed == nil {
		if merges, err := from.ask(ctx, "rev-list", "--merges", first+"^.."+last); err != nil || merges != "" {
			return ""
		}
	}
	return first + "^"
}
