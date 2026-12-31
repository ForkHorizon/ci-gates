// Tests that a clean leaves exactly the commit, touches nothing beside the checkout, and is refused wherever somebody's work
// could be lost.
package gitfiles

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

// checkout is a folder "co" with one commit, beside a file that no clean may touch.
type checkout struct {
	t      *testing.T
	parent string
	root   string
}

func newCheckout(t *testing.T) checkout {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", "/dev/null") // git/ignore
	t.Setenv("HOME", t.TempDir())
	parent := t.TempDir()
	c := checkout{t, parent, filepath.Join(parent, "co")}
	c.write("../beside/file", "mine")
	c.write("../above", "mine")
	c.write("kept", "a")
	c.write("sub/kept", "a")
	c.write(".gitignore", "out/\n")
	c.git("init", "-q")
	c.commit()
	return c
}

func (c checkout) write(path, text string) {
	c.t.Helper()
	path = filepath.Join(c.root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func (c checkout) git(args ...string) {
	c.t.Helper()
	if _, err := Git(c.t.Context(), c.root, args...); err != nil {
		c.t.Fatal(args, err)
	}
}

func (c checkout) commit() {
	c.t.Helper()
	c.git("add", ".")
	c.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "x")
}

// files are the paths under the parent with their texts, without git's own.
func (c checkout) files() string { return c.under(c.parent) }

func (c checkout) under(folder string) string {
	c.t.Helper()
	var found []string
	err := filepath.WalkDir(folder, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.IsDir() && entry.Name() == ".git" && filepath.Dir(filepath.Dir(path)) == c.parent {
			return filepath.SkipDir
		}
		if err == nil && entry.Type().IsRegular() {
			var text []byte
			text, err = os.ReadFile(path)
			found = append(found, strings.TrimPrefix(path, folder+"/")+"="+strings.TrimSpace(string(text)))
		}
		return err
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return strings.Join(found, " ")
}

func TestACleanLeavesTheCommitAndNothingElse(t *testing.T) {
	c := newCheckout(t)
	c.write("out/before", "x") // ignored files are no work
	want := strings.Replace(c.files(), " co/out/before=x", "", 1)
	d, err := NewDisposable(t.Context(), c.root, c.root, "")
	if err != nil {
		t.Fatal(err)
	}
	c.write("kept", "changed")
	c.write("new", "x")
	c.write("out/deep/log", "x")
	c.write("nested/.git/HEAD", "ref: refs/heads/main\n")
	c.git("init", "-q", "clone")
	c.write("clone/file", "x")
	if err := os.Remove(filepath.Join(c.root, "sub", "kept")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(c.parent, "beside"), filepath.Join(c.root, "link")); err != nil {
		t.Fatal(err)
	}
	c.git("-c", "core.autocrlf=false", "add", "kept", "new")
	c.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "the run commits")
	if err := d.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := c.files(); got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	if head, err := Git(t.Context(), c.root, "rev-parse", "HEAD"); err != nil || strings.TrimSpace(head) != d.commit {
		t.Errorf("at %q, %v", head, err)
	}
}

// refused are the checkouts that are not cleaned.
var refused = map[string]struct {
	before func(c *checkout) // before the run
	during func(c *checkout) // nil: the refusal comes before the run
	want   string
}{
	"a changed file":        {func(c *checkout) { c.write("kept", "mine") }, nil, "the checkout had changes before the run: kept"},
	"a new file":            {func(c *checkout) { c.write("my new", "x") }, nil, "the checkout had changes before the run: my new"},
	"a staged file":         {func(c *checkout) { c.write("my", "x"); c.git("add", "my") }, nil, "the checkout had changes before the run: my"},
	"hidden by a setting":   {func(c *checkout) { c.git("config", "status.showUntrackedFiles", "no"); c.write("my", "x") }, nil, "the checkout had changes before the run: my"},
	"a folder inside":       {func(c *checkout) { c.root = filepath.Join(c.root, "sub") }, nil, "the folder is not a full clone"},
	"no git":                {func(c *checkout) { c.root = filepath.Join(c.parent, "beside") }, nil, "the folder is not a full clone"},
	"no folder":             {func(c *checkout) { c.root = filepath.Join(c.parent, "none") }, nil, "no such file"},
	"the home folder":       {func(c *checkout) { c.t.Setenv("HOME", c.root) }, nil, "the checkout holds the home folder"},
	"the home folder in it": {func(c *checkout) { c.t.Setenv("HOME", filepath.Join(c.root, "sub")) }, nil, "the checkout holds the home folder"},
	"home behind a link": {func(c *checkout) {
		link := filepath.Join(c.t.TempDir(), "home")
		if err := os.Symlink(filepath.Join(c.root, "sub"), link); err != nil {
			c.t.Fatal(err)
		}
		c.t.Setenv("HOME", link)
	}, nil, "the checkout holds the home folder"},
	"home unknown": {func(c *checkout) { c.t.Setenv("HOME", "") }, nil, "the checkout holds the home folder"},
	"a submodule": {func(c *checkout) {
		c.git("update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,mod")
		c.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "x")
	}, nil, "the checkout has submodules"},
	"no commit": {func(c *checkout) {
		c.git("init", "-q", "../beside/empty")
		c.root = filepath.Join(c.parent, "beside", "empty")
	}, nil, "the folder is not a full clone"},
	"ignored by its owner alone": {func(c *checkout) {
		home := c.t.TempDir()
		c.t.Setenv("HOME", home)
		if err := os.WriteFile(filepath.Join(home, "ignore"), []byte("my\n"), 0o600); err != nil {
			c.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\nexcludesFile = "+home+"/ignore\n"), 0o600); err != nil {
			c.t.Fatal(err)
		}
		c.write("my", "x")
	}, nil, "the checkout had changes before the run: my"},
	"a hidden change": {func(c *checkout) {
		c.git("update-index", "--assume-unchanged", "kept")
		c.write("kept", "mine")
	}, nil, "git is told not to look"},
	"a file left out": {func(c *checkout) {
		c.git("update-index", "--skip-worktree", "kept")
		c.write("kept", "mine")
	}, nil, "git is told not to look"},
	"the run hides a file":        {func(*checkout) {}, func(c *checkout) { c.git("update-index", "--skip-worktree", "kept") }, "git is told not to look"},
	"the run switches the branch": {func(*checkout) {}, func(c *checkout) { c.git("switch", "-qc", "other") }, "the first run changed the branch"},
	"the run leaves the branch":   {func(*checkout) {}, func(c *checkout) { c.git("switch", "-q", "--detach") }, "the first run changed the branch"},
	"the run puts the repository into another folder": {func(*checkout) {}, func(c *checkout) {
		aside := filepath.Join(c.parent, "aside")
		for _, move := range [][2]string{{c.root, aside}, {filepath.Join(c.parent, "beside"), c.root}, {filepath.Join(aside, ".git"), filepath.Join(c.root, ".git")}} {
			if err := os.Rename(move[0], move[1]); err != nil {
				c.t.Fatal(err)
			}
		}
	}, "the first run replaced the repository"},
	"the run deletes the commits": {func(*checkout) {}, func(c *checkout) {
		if err := os.RemoveAll(filepath.Join(c.root, ".git")); err != nil {
			c.t.Fatal(err)
		}
	}, "the folder is not a full clone"},
	"the run holds git's lock": {func(*checkout) {}, func(c *checkout) { c.write(".git/index.lock", "") }, "index.lock"},
}

func TestWhereNothingIsCleaned(t *testing.T) {
	for name, row := range refused {
		t.Run(name, func(t *testing.T) {
			c := newCheckout(t)
			whole := c
			row.before(&c)
			before := whole.files()
			d, err := NewDisposable(t.Context(), c.root, c.root, "")
			if row.during != nil {
				if err != nil {
					t.Fatal(err)
				}
				row.during(&c)
				c.write("made/by/the/run", "x")
				before = whole.files()
				err = d.Clean(t.Context())
			}
			if err == nil || !strings.Contains(err.Error(), row.want) {
				t.Errorf("%v", err)
			}
			if row.during == nil && d != nil {
				t.Error("a checkout that may be cleaned came with the error")
			}
			if after := whole.files(); after != before {
				t.Errorf("%s\nwas %s", after, before)
			}
		})
	}
}

// TestARepositoryThatIsBrokenIsNotLookedForAbove: git goes up from a .git that is none to the next repository.
func TestARepositoryThatIsBrokenIsNotLookedForAbove(t *testing.T) {
	c := newCheckout(t)
	c.write("sub/.git/HEAD", "ref: refs/heads/main\n")
	c.write("sub/.git/index", "")
	inner := filepath.Join(c.root, "sub")
	if _, err := NewDisposable(t.Context(), inner, inner, ""); err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("%v", err)
	}
}

func TestTheRootOfTheDiskHoldsTheHomeFolder(t *testing.T) {
	info, err := os.Stat("/")
	if err != nil || !holdsHome(info) {
		t.Errorf("%v", err)
	}
	if info, err = os.Stat(t.TempDir()); err != nil || holdsHome(info) {
		t.Errorf("a temporary folder holds it too: %v", err)
	}
}

// TestTheAccountsHomeIsHeldToo: HOME may say another folder.
func TestTheAccountsHomeIsHeldToo(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	if info, err := os.Stat(account.HomeDir); err != nil || !holdsHome(info) {
		t.Errorf("%v", err)
	}
}
