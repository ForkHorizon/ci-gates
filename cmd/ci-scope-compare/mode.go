// One comparison, and the modes a run has.
package main

// mode is one way a check is started today.
type mode struct {
	name   string
	args   []string
	staged bool // the change is in the index and not committed, as a pre-commit hook sees it
	reason bool // the author said why the tests change, so the owner is asked
	agent  bool // the agent's run: with the commits, and it listens
	linked bool // in a linked worktree, where git also tells a hook GIT_DIR

	// hook is what git starts the run as, by this command; "" when no git does.
	hook string
	git  []string
}

var modes = []mode{
	{
		name: "hook-commit", args: []string{"--hook", "--tier", "commit"}, staged: true, reason: true,
		// git tells a hook the date of the author, which must be the same for both sides.
		hook: "pre-commit", git: []string{"commit", "--quiet", "--allow-empty", "--date=2000-01-01T00:00:00Z", "--message=change"},
	},
	{
		name: "hook-push", args: []string{"--hook", "--tier", "push"}, linked: true,
		hook: "pre-push", git: []string{"push", "--quiet", "origin", "HEAD:refs/heads/change"},
	},
	{name: "manual-push", args: []string{"--tier", "push"}},
	{name: "pull_request", args: []string{"--event", "pull_request", "--tier", "push"}, agent: true},
}

func modeNames() []string {
	names := make([]string, 0, len(modes))
	for _, m := range modes {
		names = append(names, m.name)
	}
	return names
}

// unit is one comparison.
type unit struct {
	repo       *repository
	pull       int
	head, base string
	mode       mode
	known      fixture // the repository's, or a variant of it
}
