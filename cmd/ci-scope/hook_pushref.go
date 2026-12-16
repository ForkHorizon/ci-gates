// Reads the local branch a git push names, so the target is what was pushed even if the checkout moved after it.
package main

import (
	"slices"
	"strings"
)

// pushedBranches are the local branches the refspecs of git push arguments (after "push") name, in order; "HEAD"
// stands for the checked-out branch (no refspec, or HEAD as the source). Tags and deletions name none.
func pushedBranches(args []string) []string {
	positional := []string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positional = append(positional, args[i+1:]...)
			i = len(args)
		case arg == "-o" || arg == "--push-option" || arg == "--repo" || arg == "--receive-pack" || arg == "--exec":
			i++
		case strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--"):
			if _, value, option := strings.Cut(arg[1:], "o"); option && value == "" {
				i++ // -o <value>
			}
		case !strings.HasPrefix(arg, "-"):
			positional = append(positional, arg)
		}
	}
	if len(positional) < 2 {
		return []string{"HEAD"}
	}
	branches := []string{}
	for i := 1; i < len(positional); i++ { // positional[0] is the remote
		if positional[i] == "tag" { // "tag <name>"
			i++
			continue
		}
		source, _, _ := strings.Cut(strings.TrimPrefix(positional[i], "+"), ":")
		switch {
		case source == "@":
			branches = append(branches, "HEAD")
		case source != "" && !strings.HasPrefix(source, "refs/tags/"):
			branches = append(branches, strings.TrimPrefix(source, "refs/heads/"))
		}
	}
	return branches
}

// namedTarget picks the branch a directory's pushes sent, from the names they gave ("HEAD": the branch checked out
// then, the checkout not moved since): HEAD's own branch when it was named or nothing was (as before), else the
// last name that is a local branch, with its commit; "" for HEAD.
func namedTarget(root, current string, names []string) (branch, head string) {
	// ponytail: "git push -u origin HEAD && gh pr create && git switch main" still records main: the reflog (@{-N})
	// names the pushed branch, but an older one after a failed switch. A switch from a subdirectory is not matched.
	var heads map[string]string
	kept := []string{}
	for _, name := range names {
		if checkouts, ok := strings.CutPrefix(name, "HEAD?"); ok { // HEAD, unless a later checkout named a branch
			if heads == nil {
				heads = branchHeads(root)
			}
			if slices.ContainsFunc(strings.Split(checkouts, "?"), func(c string) bool { return heads[c] != "" }) {
				continue
			}
			name = "HEAD"
		}
		kept = append(kept, name)
	}
	if len(kept) == 0 || slices.Contains(kept, "HEAD") || slices.Contains(kept, current) {
		return "", ""
	}
	if heads == nil {
		heads = branchHeads(root)
	}
	names = kept
	for i := len(names) - 1; i >= 0; i-- {
		if head := heads[names[i]]; head != "" {
			return names[i], head
		}
	}
	return "", ""
}

// branchHeads maps each local branch of root to its commit, in one git call. Names are compared exactly afterwards:
// feature~1 or feature@{u} are no branch, nor Feature on a case-insensitive disk.
func branchHeads(root string) map[string]string {
	heads := map[string]string{}
	out, err := git(root, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/")
	if err != nil {
		return heads
	}
	for _, line := range strings.Split(out, "\n") {
		if head, ref, _ := strings.Cut(line, " "); headPattern.MatchString(head) {
			heads[strings.TrimPrefix(ref, "refs/heads/")] = head
		}
	}
	return heads
}

// branchMove: whether git switch/checkout args may move HEAD to another commit, and for a checkout of one name
// that may be a branch or a file, that name (a move only if it is a local branch, decided by namedTarget).
func branchMove(args []string) (bool, string) {
	if args[0] != "switch" && args[0] != "checkout" {
		return false, ""
	}
	creates, definite, positional := false, false, []string{}
	for _, arg := range args[1:] {
		switch {
		case arg == "--" || arg == "-p" || arg == "--patch" || strings.HasPrefix(arg, "--pathspec-from-file"):
			return false, "" // files
		case slices.Contains([]string{"-c", "-C", "-b", "-B", "--create", "--force-create"}, arg):
			creates = true
		case len(arg) > 2 && slices.Contains([]string{"-c", "-C", "-b", "-B"}, arg[:2]): // -bname
			creates, positional = true, append(positional, arg[2:])
		case arg == "-t" || strings.HasPrefix(arg, "--track") || arg == "--detach":
			definite = true
		case arg == "-" || !strings.HasPrefix(arg, "-"):
			positional = append(positional, arg)
		}
	}
	switch {
	case creates: // a new branch at HEAD keeps its commit; a start point after the name moves it
		return len(positional) > 1, ""
	case args[0] == "switch" || definite:
		return len(positional) > 0, ""
	case len(positional) == 1 && positional[0] != "-":
		return true, positional[0]
	}
	return len(positional) == 1, "" // checkout -; several names are files of a branch
}
