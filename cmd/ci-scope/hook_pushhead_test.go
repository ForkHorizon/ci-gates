// Tests that a push of HEAD followed by switches in the same command records the branch pushed (HEAD reflog).
package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// earlierRepo is branchRepo (on feature, with a branch other at main) set up by an earlier command: its reflog
// entries are dated a minute ago and the session's previous command ended 30 s ago. before runs in that earlier
// command too; the test's own git steps after it belong to the recorded command.
func earlierRepo(t *testing.T, before ...[]string) (root, feature string) {
	t.Helper()
	t.Setenv("GIT_COMMITTER_DATE", time.Now().Add(-time.Minute).Format(time.RFC3339))
	root, _, feature = branchRepo(t)
	runGit(t, root, "branch", "other", "main")
	for _, args := range before {
		runGit(t, root, args...)
	}
	t.Setenv("GIT_COMMITTER_DATE", "")
	ended := strconv.FormatInt(time.Now().Add(-30*time.Second).UnixMilli(), 10)
	if err := os.MkdirAll(sessionsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionsDir(), sid+".ended"), []byte(ended), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, feature
}

func runSteps(t *testing.T, root string, steps [][]string) {
	t.Helper()
	for _, args := range steps {
		runGit(t, root, args...)
	}
}

func TestPushedHeadThenGhThenSwitch(t *testing.T) {
	root, feature := earlierRepo(t)
	runSteps(t, root, [][]string{{"switch", "-q", "main"}})
	sessionWith(t, sid)
	if got := recordPush(t, root, "git push -u origin HEAD && gh pr create --fill && git switch main"); got.Head != feature || got.Branch != "feature" {
		t.Fatalf("recorded %s on %q, want the pushed feature %s", got.Head, got.Branch, feature)
	}
}

func TestPushedHeadThroughSeveralMoves(t *testing.T) {
	for command, steps := range map[string][][]string{
		"git push && git switch main && git switch other":                         {{"switch", "-q", "main"}, {"switch", "-q", "other"}},
		"git push && git switch -c tmp && git switch main":                        {{"switch", "-q", "-c", "tmp"}, {"switch", "-q", "main"}},
		"git push && git checkout README.md && git switch main":                   {{"switch", "-q", "main"}},
		"gh pr create --fill; git checkout main && git commit --allow-empty -m x": {{"checkout", "-q", "main"}, {"commit", "-q", "--allow-empty", "-m", "x"}},
		"git push; git switch main; git switch main":                              {{"switch", "-q", "main"}, {"switch", "-q", "main"}},
		"git rebase -q main feature && git push && git switch main":               {{"rebase", "-q", "main", "feature"}, {"switch", "-q", "main"}},
		// a rebase lands on other without a checkout entry: the switch before it still tells what was pushed
		"git push && git switch main && git rebase -q main other": {{"switch", "-q", "main"}, {"rebase", "-q", "main", "other"}},
	} {
		root, feature := earlierRepo(t)
		runSteps(t, root, steps)
		sessionWith(t, sid)
		if got := recordPush(t, root, command); got.Head != feature || got.Branch != "feature" {
			t.Errorf("%s: recorded %s on %q, want feature %s", command, got.Head, got.Branch, feature)
		}
	}
}

// When this command's checkout entries are not exactly its moves, the hook does not guess: HEAD stays the target.
func TestPushedHeadReflogMustMatchTheMoves(t *testing.T) {
	for _, tc := range []struct {
		command       string
		before, steps [][]string
	}{
		{"git push && git switch main", nil, nil},                                                       // the switch failed
		{"git push && git switch main && git switch other", nil, [][]string{{"switch", "-q", "other"}}}, // the first failed
		{"git push && git switch other", nil, [][]string{{"switch", "-q", "main"}}},                     // ran something else
		{"git push && gh pr checkout 5", nil, nil},                                                      // failed, names nothing
		{"git push && git switch a && git switch b", nil, nil},                                          // more moves than entries
		// skipped by the shell: the entry that brought HEAD to main is the earlier command's
		{"git push origin HEAD; [ x ] || git switch main", [][]string{{"switch", "-q", "main"}}, nil},
		{"git push && git co main && git switch other", nil, [][]string{{"switch", "-q", "main"}, {"switch", "-q", "other"}}}, // alias
		{"git push && git switch other", nil, [][]string{{"switch", "-q", "main"}, {"switch", "-q", "other"}}},                // another session
		// an unnamed move before the push may have failed: a later unseen entry would take its place
		{"gh pr checkout 5; git push origin HEAD; ./sw.sh; git switch other", nil, [][]string{{"switch", "-q", "main"}, {"switch", "-q", "other"}}},
		{"git push && git checkout -", nil, [][]string{{"checkout", "-q", "-"}}}, // unnamed: may have written nothing
		// merge -d wrote nothing; an entry the scan does not see (stash branch) would fill in for it
		{"git stash branch fix && git push -u origin HEAD && gh pr merge --auto --squash -d", [][]string{{"switch", "-q", "main"}}, [][]string{{"switch", "-q", "-c", "fix"}}},
		// a rebase or rename moves HEAD between the push and the switch without an entry
		{"git push && git rebase -q main other && git switch main", nil, [][]string{{"rebase", "-q", "main", "other"}, {"switch", "-q", "main"}}},
		{"git push && git branch -m renamed && git switch main", nil, [][]string{{"branch", "-m", "renamed"}, {"switch", "-q", "main"}}},
	} {
		root, _ := earlierRepo(t, tc.before...)
		runSteps(t, root, tc.steps)
		current, head := runGit(t, root, "branch", "--show-current"), runGit(t, root, "rev-parse", "HEAD")
		sessionWith(t, sid)
		if got := recordPush(t, root, tc.command); got.Branch != current || got.Head != head {
			t.Errorf("%s: recorded %s on %q, want HEAD %s on %s", tc.command, got.Head, got.Branch, head, current)
		}
	}
}

// The session's first command has no start to read the reflog from: HEAD stays the target.
func TestPushedHeadNeedsTheCommandStart(t *testing.T) {
	root, _ := earlierRepo(t)
	if err := os.Remove(filepath.Join(sessionsDir(), sid+".ended")); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "reflog", "expire", "--expire=all", "--all") // only this command's move is left
	runSteps(t, root, [][]string{{"switch", "-q", "main"}})
	sessionWith(t, sid)
	if got := recordPush(t, root, "git push && git switch main"); got.Branch != "main" {
		t.Fatalf("recorded %q, want HEAD main", got.Branch)
	}
	ended, err := os.ReadFile(filepath.Join(sessionsDir(), sid+".ended"))
	if ms, _ := strconv.ParseInt(string(ended), 10, 64); err != nil || time.Since(time.UnixMilli(ms)).Abs() > time.Minute {
		t.Fatalf("this command's end was not recorded for the next one: %q %v", ended, err)
	}
}

// The usual agent sequence: a new branch, a commit, the push and pull request, back to main.
func TestPushedHeadAfterMovesBeforeThePush(t *testing.T) {
	root, _ := earlierRepo(t, []string{"switch", "-q", "main"})
	runSteps(t, root, [][]string{{"switch", "-q", "-c", "fix"}, {"commit", "-q", "--allow-empty", "-m", "fix"}})
	fix := runGit(t, root, "rev-parse", "HEAD")
	runSteps(t, root, [][]string{{"switch", "-q", "main"}})
	sessionWith(t, sid)
	command := "git switch -c fix && git commit --allow-empty -m fix && git push -u origin HEAD && gh pr create --fill && git switch main"
	if got := recordPush(t, root, command); got.Head != fix || got.Branch != "fix" {
		t.Fatalf("recorded %s on %q, want fix %s", got.Head, got.Branch, fix)
	}
}

// An entry in the second the previous command ended may be that command's: it is not counted as this one's.
func TestPushedHeadSameSecondAsThePreviousCommand(t *testing.T) {
	root, _ := earlierRepo(t)
	second := time.Now().Add(-10 * time.Second).Unix()
	t.Setenv("GIT_COMMITTER_DATE", strconv.FormatInt(second, 10)+" +0000")
	runGit(t, root, "switch", "-q", "main") // the previous command's last step
	t.Setenv("GIT_COMMITTER_DATE", "")
	ended := strconv.FormatInt(second*1000+500, 10)
	if err := os.WriteFile(filepath.Join(sessionsDir(), sid+".ended"), []byte(ended), 0o600); err != nil {
		t.Fatal(err)
	}
	sessionWith(t, sid)
	if got := recordPush(t, root, "git push origin HEAD; [ x ] || git switch main"); got.Branch != "main" {
		t.Fatalf("recorded %q, want HEAD main", got.Branch)
	}
}

// When the text order may not be the run order (a function, a push sent to the background), the reflog is not read.
func TestPushedHeadOutOfOrderCommands(t *testing.T) {
	for _, command := range []string{"f(){ git push origin HEAD; }; git switch main; f", "f ( ) { git push origin HEAD; }; git switch main; f",
		"function f\n{ git push origin HEAD; }\ngit switch main\nf",
		"git push origin HEAD & git switch main"} {
		root, _ := earlierRepo(t)
		runSteps(t, root, [][]string{{"switch", "-q", "main"}}) // ran before the push
		sessionWith(t, sid)
		if got := recordPush(t, root, command); got.Branch != "main" {
			t.Errorf("%s: recorded %q, want HEAD main", command, got.Branch)
		}
	}
}

// "()" in quoted text or $(...) defines no function: the reflog is still read.
func TestPushedHeadParenthesesInText(t *testing.T) {
	root, feature := earlierRepo(t)
	runSteps(t, root, [][]string{{"switch", "-q", "main"}})
	sessionWith(t, sid)
	command := `git commit -m 'fix parse()' --allow-empty; x=$(git rev-parse HEAD); git push origin HEAD && git switch main`
	if got := recordPush(t, root, command); got.Head != feature || got.Branch != "feature" {
		t.Fatalf("recorded %s on %q, want feature %s", got.Head, got.Branch, feature)
	}
}

func TestHeadOnRemoteInSingleBranchClone(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	root, _ := pushedRepo(t, t.TempDir(), true)
	runGit(t, root, "config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	runGit(t, root, "checkout", "-q", "-b", "feat")
	runGit(t, root, "commit", "-q", "--allow-empty", "-m", "two")
	runGit(t, root, "push", "-q", "-u", "origin", "feat")
	if pushed, known := headOnRemote(t.Context(), root, runGit(t, root, "rev-parse", "HEAD")); !pushed || !known {
		t.Fatalf("pushed=%v known=%v", pushed, known)
	}
	if pushed := core.IsPushed(core.Target{Root: root, Head: runGit(t, root, "rev-parse", "HEAD")}); pushed == nil || !*pushed {
		t.Fatal("ci-scope wait disagrees with the hooks in a single-branch clone")
	}
	full, _ := pushedRepo(t, t.TempDir(), false) // every branch fetched: an unpushed commit is not on the remote
	if pushed, known := headOnRemote(t.Context(), full, runGit(t, full, "rev-parse", "HEAD")); pushed || !known {
		t.Fatalf("unpushed: pushed=%v known=%v", pushed, known)
	}
}

func TestIsPushedWithoutOriginOrWithoutRemote(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	root, head := pushedRepo(t, t.TempDir(), false)
	runGit(t, root, "remote", "rename", "origin", "upstream") // a fork's remote: still every branch fetched
	assertNotPushed(t, root, head)
	runGit(t, root, "remote", "remove", "upstream")
	assertNotPushed(t, root, head)
}

func assertNotPushed(t *testing.T, root, head string) {
	t.Helper()
	if pushed := core.IsPushed(core.Target{Root: root, Head: head}); pushed == nil || *pushed {
		t.Fatalf("isPushed=%v, want false", pushed)
	}
	if pushed, known := headOnRemote(t.Context(), root, head); pushed || !known {
		t.Fatalf("headOnRemote=%v,%v", pushed, known)
	}
}

func TestHeadOnRemoteInWorktreeOfBareClone(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	origin, _ := pushedRepo(t, t.TempDir(), true)
	bare := filepath.Join(t.TempDir(), "repo.git")
	runGit(t, origin, "clone", "-q", "--bare", ".", bare)
	runGit(t, bare, "remote", "set-url", "origin", origin)
	worktree := filepath.Join(t.TempDir(), "feat")
	runGit(t, bare, "worktree", "add", "-q", "-b", "feat", worktree)
	runGit(t, worktree, "commit", "-q", "--allow-empty", "-m", "two")
	runGit(t, worktree, "push", "-q", "-u", "origin", "feat")
	if pushed, known := headOnRemote(t.Context(), worktree, runGit(t, worktree, "rev-parse", "HEAD")); !pushed || !known {
		t.Fatalf("pushed=%v known=%v", pushed, known)
	}
}
