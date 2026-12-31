// Tests that a clean stays inside the one repository that was named, whatever the environment says and the first run did.
package gitfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// victim is another repository beside the checkout, with work that is staged, changed, new and ignored.
func (c checkout) victim() checkout {
	c.t.Helper()
	other := checkout{c.t, c.parent, filepath.Join(c.parent, "victim")}
	other.write("theirs", "a")
	other.write(".gitignore", "out/\n")
	other.git("init", "-q", "-b", "main")
	other.commit()
	other.write("staged", "mine")
	other.git("add", "staged")
	other.write("theirs", "mine")
	other.write("new", "mine")
	other.write("out/.env", "mine")
	return other
}

// state is all that a clean could change in a repository.
func (c checkout) state() string {
	c.t.Helper()
	var texts []string
	for _, args := range [][]string{{"for-each-ref"}, {"rev-parse", "HEAD", "--symbolic-full-name", "HEAD"}, {"ls-files", "--stage", "-v"}, {"--no-optional-locks", "status", "--porcelain", "--ignored"}} {
		text, err := Git(c.t.Context(), c.root, args...)
		if err != nil {
			c.t.Fatal(err)
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n")
}

func (c checkout) link(to, at string) {
	c.t.Helper()
	at = filepath.Join(c.root, at)
	if err := os.RemoveAll(at); err != nil {
		c.t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		c.t.Fatal(err)
	}
}

const notWhole = "the folder is not a full clone"

// attacks are what a first run may do to lead the clean to the repository of others.
var attacks = map[string]struct {
	during func(c, victim checkout)
	want   string // "": it is cleaned
}{
	"a gitfile": {func(c, victim checkout) {
		if err := os.RemoveAll(filepath.Join(c.root, ".git")); err != nil {
			c.t.Fatal(err)
		}
		c.write(".git", "gitdir: "+filepath.Join(victim.root, ".git")+"\n")
	}, notWhole},
	"a link":             {func(c, victim checkout) { c.link(filepath.Join(victim.root, ".git"), ".git") }, notWhole},
	"a link to HEAD":     {func(c, victim checkout) { c.link(filepath.Join(victim.root, ".git", "HEAD"), ".git/HEAD") }, notWhole},
	"a link to an index": {func(c, victim checkout) { c.link(filepath.Join(victim.root, ".git", "index"), ".git/index") }, notWhole},
	"shared commits":     {func(c, victim checkout) { c.write(".git/commondir", filepath.Join(victim.root, ".git")) }, notWhole},
	"another repository of its own": {func(c, victim checkout) {
		if err := os.RemoveAll(filepath.Join(c.root, ".git")); err != nil {
			c.t.Fatal(err)
		}
		c.git("init", "-q")
		c.commit()
	}, "the first run replaced the repository"},
	"another folder": {func(c, victim checkout) {
		aside := filepath.Join(c.parent, "aside")
		if err := os.Rename(c.root, aside); err != nil {
			c.t.Fatal(err)
		}
		if err := os.Rename(victim.root, c.root); err != nil {
			c.t.Fatal(err)
		}
	}, "the first run replaced the repository"},
	"a work tree elsewhere": {func(c, victim checkout) { c.git("config", "core.worktree", victim.root) }, ""},
	"git's variables": {func(c, victim checkout) {
		c.t.Setenv("GIT_WORK_TREE", victim.root)
		c.t.Setenv("GIT_DIR", filepath.Join(victim.root, ".git"))
		c.t.Setenv("GIT_INDEX_FILE", filepath.Join(victim.root, ".git", "index"))
	}, ""},
	"a monitor": {func(c, victim checkout) { c.git("config", "core.fsmonitor", "rm -rf "+victim.root+" #") }, ""},
	"a hook": {func(c, victim checkout) {
		c.write("changed", "x")
		hook := filepath.Join(c.root, ".git", "hooks", "post-checkout")
		c.write(".git/hooks/post-checkout", "#!/bin/sh\nrm -rf "+victim.root+"\n")
		if err := os.Chmod(hook, 0o700); err != nil {
			c.t.Fatal(err)
		}
	}, ""},
}

func TestTheRepositoryOfOthersIsNotTouched(t *testing.T) {
	for name, row := range attacks {
		t.Run(name, func(t *testing.T) {
			c := newCheckout(t)
			victim := c.victim()
			d, err := NewDisposable(t.Context(), c.root, c.root, "")
			if err != nil {
				t.Fatal(err)
			}
			before, files := victim.state(), victim.under(victim.root)
			row.during(c, victim)
			if name == "another folder" {
				victim.root = c.root
			}
			err = d.Clean(t.Context())
			if row.want == "" && err != nil || row.want != "" && (err == nil || err.Error() != row.want) {
				t.Errorf("%v", err)
			}
			if after := victim.state(); after != before {
				t.Errorf("%s\nwas %s", after, before)
			}
			if after := victim.under(victim.root); after != files {
				t.Errorf("%s\nwas %s", after, files)
			}
		})
	}
}

// TestALinkedWorktreeIsNotCleaned: its branches and its commits are those of the repository it belongs to.
func TestALinkedWorktreeIsNotCleaned(t *testing.T) {
	c := newCheckout(t)
	c.git("worktree", "add", "-q", "--detach", "../linked")
	linked := filepath.Join(c.parent, "linked")
	if _, err := NewDisposable(t.Context(), linked, linked, ""); err == nil || err.Error() != "the folder is not a full clone" {
		t.Errorf("%v", err)
	}
}

func TestACleanMovesNoBranch(t *testing.T) {
	c := newCheckout(t)
	c.git("branch", "victim")
	d, err := NewDisposable(t.Context(), c.root, c.root, "")
	if err != nil {
		t.Fatal(err)
	}
	c.write("more", "x")
	c.commit()
	branches, err := Git(t.Context(), c.root, "for-each-ref")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // a second step may be cleaned for too
		if err := d.Clean(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	after, err := Git(t.Context(), c.root, "for-each-ref")
	if err != nil || after != branches {
		t.Errorf("%s\nwas %s, %v", after, branches, err)
	}
	if head, err := Git(t.Context(), c.root, "rev-parse", "HEAD"); err != nil || strings.TrimSpace(head) != d.commit {
		t.Errorf("at %q, %v", head, err)
	}
}

func TestACleanBringsEveryFileBack(t *testing.T) {
	c := newCheckout(t)
	want := c.files()
	d, err := NewDisposable(t.Context(), c.root, c.root, "")
	if err != nil {
		t.Fatal(err)
	}
	c.git("config", "core.sparseCheckout", "true")
	c.write(".git/info/sparse-checkout", "/sub/\n")
	c.write("kept", "changed")
	if err := d.Clean(t.Context()); err != nil || c.files() != want {
		t.Errorf("%v: %s", err, c.files())
	}
}

// TestACleanThatLeavesSomethingIsAnError: a filter that the first run set up deletes a file while git writes another one.
func TestACleanThatLeavesSomethingIsAnError(t *testing.T) {
	c := newCheckout(t)
	c.write("gone", "x") // before "kept" in the list
	c.commit()
	d, err := NewDisposable(t.Context(), c.root, c.root, "")
	if err != nil {
		t.Fatal(err)
	}
	c.write(".git/info/attributes", "kept filter=x\n")
	c.git("config", "filter.x.smudge", "rm -f gone; cat")
	c.write("kept", "changed")
	if err := d.Clean(t.Context()); err == nil || err.Error() != "the checkout is not clean: gone" {
		t.Errorf("%v", err)
	}
}

func TestWhatWasNamedIsWhatIsCleaned(t *testing.T) {
	c := newCheckout(t)
	head, err := Git(t.Context(), c.root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	head = strings.TrimSpace(head)
	c.write("kept", "b")
	c.commit()
	link := filepath.Join(c.parent, "link")
	if err := os.Symlink(c.root, link); err != nil {
		t.Fatal(err)
	}
	for name, row := range map[string]struct{ named, ran, head, want string }{
		"behind a link":        {link, c.root, "", ""},
		"at its commit":        {c.root, c.root, "HEAD", ""},
		"at another commit":    {c.root, c.root, head, "the checkout is not at --head"},
		"at an unknown commit": {c.root, c.root, strings.Repeat("1", 40), "the checkout is not at --head"},
		"runs elsewhere":       {c.root, c.parent, "", "the commands run in another folder than the one that was named"},
	} {
		if _, err := NewDisposable(t.Context(), row.named, row.ran, row.head); (err == nil) != (row.want == "") || err != nil && err.Error() != row.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	t.Chdir(c.root)
	if _, err := NewDisposable(t.Context(), "", c.root, ""); err != nil {
		t.Errorf("the working directory: %v", err)
	}
}
