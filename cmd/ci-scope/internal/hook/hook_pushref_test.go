// Tests that the push hook records the branch a push named, not where the checkout moved afterwards.
package hook

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// branchRepo is a pushed repository on main with a branch feature one commit ahead, checked out.
func branchRepo(t *testing.T) (root, main, feature string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root, main = pushedRepo(t, filepath.Join(t.TempDir(), "repo"), true)
	runGit(t, root, "switch", "-q", "-c", "feature")
	runGit(t, root, "commit", "-q", "--allow-empty", "-m", "two")
	return root, main, runGit(t, root, "rev-parse", "HEAD")
}

func recordPush(t *testing.T, dir, command string) sessionTarget {
	t.Helper()
	if code := runHookPushed("codex", false, pushedInput(command, dir), newFakeHook(nil).env(), &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	got := readSession(sid)
	if len(got) == 0 {
		t.Fatal("nothing recorded")
	}
	return got[len(got)-1]
}

func TestPushedBranches(t *testing.T) {
	for args, want := range map[string]string{
		"": "HEAD", "origin": "HEAD", "-u origin": "HEAD", "origin HEAD": "HEAD", "origin HEAD:main": "HEAD", "origin :gone": "",
		"-u origin feature": "feature", "origin +feature:feat/x": "feature", "origin refs/heads/a/b": "a/b",
		"origin a b": "a b", "origin a tag v1": "a", "origin refs/tags/v1": "", "origin a refs/tags/v1:refs/tags/v1": "a",
		"-o ci.skip origin feature": "feature", "--push-option ci.skip origin": "HEAD", "-oci.skip origin x": "x",
		"-uo ci.skip origin feature": "feature", "-fu origin feature": "feature", "--all": "HEAD", "origin @": "HEAD",
		"--force-with-lease origin -- -dash": "-dash",
	} {
		if got := strings.Join(pushedBranches(strings.Fields(args)), " "); got != want {
			t.Errorf("git push %s: %q, want %q", args, got, want)
		}
	}
}

func TestPushedRecordsNamedBranchAfterSwitchingAway(t *testing.T) {
	root, _, feature := branchRepo(t)
	sessionWith(t, sid)
	runGit(t, root, "switch", "-q", "main")
	got := recordPush(t, root, "git push -q -u origin feature; git switch main")
	if got.Head != feature || got.Branch != "feature" {
		t.Fatalf("recorded %s on %q, want the pushed %s on feature", got.Head, got.Branch, feature)
	}
}

// A later push or PR command in the same directory that names no branch does not hide the one named before it.
func TestPushedNamedBranchSurvivesLaterUnnamedCommands(t *testing.T) {
	root, _, feature := branchRepo(t)
	runGit(t, root, "tag", "v1")
	runGit(t, root, "switch", "-q", "main")
	for _, then := range []string{"gh pr create --fill", "git push origin v1", "git push --follow-tags", "git push origin HEAD"} {
		sessionWith(t, sid)
		command := "git push -u origin feature && " + then + "; git switch main"
		if got := recordPush(t, root, command); got.Head != feature || got.Branch != "feature" || len(readSession(sid)) != 1 {
			t.Fatalf("%s: recorded %+v, want feature %s only", command, readSession(sid), feature)
		}
	}
}

// HEAD's own branch among the named ones stays the target, as before the names were read.
func TestPushedHeadAmongTheNamedBranchesStays(t *testing.T) {
	root, main, feature := branchRepo(t)
	for _, command := range []string{"git push origin feature main", "git push origin main && git push origin feature", "git push origin main feature:x"} {
		sessionWith(t, sid)
		if got := recordPush(t, root, command); got.Head != feature || got.Branch != "feature" || len(readSession(sid)) != 1 {
			t.Fatalf("%s: recorded %+v, want feature %s, not main %s", command, readSession(sid), feature, main)
		}
	}
	runGit(t, root, "switch", "-q", "main")
	sessionWith(t, sid)
	if got := recordPush(t, root, "git push origin feature && git push origin x/none"); got.Head != feature || got.Branch != "feature" {
		t.Fatalf("last name that is a branch: %+v", got)
	}
	runGit(t, root, "branch", "second", "feature")
	sessionWith(t, sid)
	if got := recordPush(t, root, "git push origin feature second"); got.Branch != "second" {
		t.Fatalf("the last of two branches: %+v", got)
	}
}

// An unnamed push or gh pr create of the branch still checked out keeps it the target over a branch named beside it.
func TestPushedUnmovedHeadStaysOverANamedBranch(t *testing.T) {
	root, _, feature := branchRepo(t)
	runGit(t, root, "branch", "backup", "main")
	for _, command := range []string{"git push && git push origin backup", "git push origin backup && gh pr create --fill",
		"git push -u origin HEAD && git push origin backup"} {
		sessionWith(t, sid)
		if got := recordPush(t, root, command); got.Head != feature || got.Branch != "feature" || len(readSession(sid)) != 1 {
			t.Fatalf("%s: recorded %+v, want feature %s", command, readSession(sid), feature)
		}
	}
}

// Commands after the pushes that keep HEAD's commit do not forget that HEAD was pushed; those that move it do.
func TestPushedWhichCheckoutsForgetHead(t *testing.T) {
	root, _, feature := branchRepo(t)
	runGit(t, root, "branch", "backup", "main")
	for then, want := range map[string]string{
		"git checkout -- README.md": "feature", "git checkout -p": "feature", "git checkout ./README.md": "feature",
		"git switch -c next": "feature", "git switch -q -c next": "feature", "git checkout -b next": "feature",
		"git switch main": "backup", "git checkout main": "backup", "git switch -c next origin/main": "backup",
		"gh pr checkout 5": "backup", "git -C /elsewhere switch main": "feature", "git status": "feature",
		"git checkout .": "feature", "git checkout README.md": "feature", "git checkout main -- f": "feature",
		"git checkout a b": "feature", "git checkout --pathspec-from-file=f": "feature", "git switch --create next": "feature",
		"git checkout -bnext": "feature", "git switch -c next -q": "feature", "git switch -c next --no-track": "feature",
		"git switch --detach": "feature", "git checkout -t origin/main": "backup", "git checkout --detach main": "backup",
		"git checkout -": "backup", "gh pr merge 5 -d": "backup", "gh pr merge 5": "feature",
		"git checkout README.md && git switch main": "backup", "git checkout README.md && git checkout main": "backup",
		"git checkout README.md && git checkout f.txt": "feature", "git checkout -bnext origin/main": "backup",
	} {
		sessionWith(t, sid)
		got := recordPush(t, root, "git push && git push origin backup && "+then)
		if (want == "feature") != (got.Head == feature) || want == "backup" && got.Branch != "backup" {
			t.Errorf("%s: recorded %s on %q, want %s", then, got.Head, got.Branch, want)
		}
	}
	sessionWith(t, sid)
	if got := recordPush(t, root, "git push origin @ backup"); got.Head != feature || got.Branch != "feature" {
		t.Errorf("@ is HEAD: recorded %s on %q", got.Head, got.Branch)
	}
}

// A tag with the branch's name does not change the branch's key (symbolic-ref --short would say heads/feature).
func TestPushedBranchKeyWithATagOfTheSameName(t *testing.T) {
	root, _, _ := branchRepo(t)
	runGit(t, root, "tag", "feature", "main")
	sessionWith(t, sid)
	if got := recordPush(t, root, "git push"); got.Branch != "feature" {
		t.Fatalf("branch %q, want feature", got.Branch)
	}
}

// Each directory keeps the names its own pushes gave.
func TestPushedNamesPerDirectory(t *testing.T) {
	a, _, featureA := branchRepo(t)
	b, _, featureB := branchRepo(t)
	runGit(t, a, "switch", "-q", "main")
	runGit(t, b, "branch", "-m", "feature", "other") // both are owner/repo: another branch is another target
	runGit(t, b, "switch", "-q", "main")
	sessionWith(t, sid)
	recordPush(t, a, "git push origin feature; git -C "+b+" push origin other; git -C "+b+" switch main")
	heads := map[string]string{}
	for _, st := range readSession(sid) {
		heads[st.RepositoryRoot] = st.Head
	}
	if heads[a] != featureA || heads[b] != featureB {
		t.Fatalf("want each repository's feature: %+v", readSession(sid))
	}
}

func TestPushedKeepsHeadWhenTheNameIsNoLocalBranch(t *testing.T) {
	root, main, feature := branchRepo(t)
	runGit(t, root, "switch", "-q", "-c", "other")
	runGit(t, root, "commit", "-q", "--allow-empty", "-m", "other")
	other := runGit(t, root, "rev-parse", "HEAD")
	for _, command := range []string{"git push origin " + main + ":main", "git push origin origin/main:x", "git push origin HEAD", "git push",
		"gh pr create --fill", "git push origin feature~1:feature", "git push origin feature@{u}:x", "git push origin feature^:x",
		"git push origin Feature", "git push origin feat", "git push origin 'feat*'"} {
		sessionWith(t, sid)
		if got := recordPush(t, root, command); got.Head != other || got.Branch != "other" {
			t.Fatalf("%s: recorded %s on %q, want HEAD %s on other (not feature %s)", command, got.Head, got.Branch, other, feature)
		}
	}
}

// The local name keys the target, as HEAD's branch does: feature:feat/x and a later plain push are one target.
func TestPushedRenamingRefspecKeepsTheLocalBranch(t *testing.T) {
	root, _, _ := branchRepo(t)
	sessionWith(t, sid)
	runGit(t, root, "switch", "-q", "main")
	recordPush(t, root, "git push origin feature:feat/x; git switch main")
	runGit(t, root, "switch", "-q", "feature")
	runGit(t, root, "commit", "-q", "--allow-empty", "-m", "three")
	got := recordPush(t, root, "git push")
	if all := readSession(sid); len(all) != 1 || got.Branch != "feature" || got.Previous == nil {
		t.Fatalf("want one feature target replacing the first: %+v", all)
	}
}

// Another worktree's push of its own branch never becomes this checkout's target.
func TestPushedWorktreeRecordsItsOwnHead(t *testing.T) {
	root, main, feature := branchRepo(t)
	runGit(t, root, "switch", "-q", "main")
	other := filepath.Join(t.TempDir(), "wt")
	runGit(t, root, "worktree", "add", "-q", other, "feature")
	runGit(t, other, "push", "-q", "origin", "feature")
	sessionWith(t, sid)
	if got := recordPush(t, root, "gh pr create --fill"); got.Head != main || got.Branch != "main" {
		t.Fatalf("recorded %s on %q, want this checkout's %s on main (not %s)", got.Head, got.Branch, main, feature)
	}
}

// A switch in one checkout does not make another checkout's plain push unknown.
func TestPushedSwitchElsewhereKeepsThisHead(t *testing.T) {
	a, _, featureA := branchRepo(t)
	b, _, _ := branchRepo(t)
	runGit(t, a, "branch", "backup", "main")
	sessionWith(t, sid)
	recordPush(t, a, "git push && git push origin backup; git -C "+b+" switch main")
	if got := readSession(sid); len(got) != 1 || got[0].Head != featureA || got[0].Branch != "feature" {
		t.Fatalf("want a's feature %s: %+v", featureA, got)
	}
}
