// Putting a disposable checkout back to its commit. This is the one place where this program deletes files that are not its
// own, so it trusts neither the environment nor what the project's code did to the repository.
package gitfiles

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
)

// Disposable is a checkout that nobody works in, as it was before the project's code ran in it.
type Disposable struct {
	root      string      // absolute, without links
	at        fs.FileInfo // of root
	git       fs.FileInfo // of root/.git
	commit    string
	reference string // the branch HEAD is on; "": none
}

// NewDisposable remembers the checkout that the caller has named and declared disposable. ran is the folder in which the
// commands run and head the commit under check, "" when it was not told. An error says why the folder must not be cleaned
// all the same: a change that is there before the run is somebody's work.
func NewDisposable(ctx context.Context, named, ran, head string) (*Disposable, error) {
	root, err := filepath.Abs(cmp.Or(named, "."))
	if err != nil {
		return nil, err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	d := &Disposable{root: root}
	if d.at, d.git, err = d.folders(); err != nil {
		return nil, err
	}
	if other, err := os.Stat(ran); err != nil || !os.SameFile(d.at, other) {
		return nil, errors.New("the commands run in another folder than the one that was named")
	}
	if err = d.mayClean(ctx); err != nil {
		return nil, err
	}
	if changed, err := d.changed(ctx); err != nil || changed != "" {
		return nil, whyNot(err, "the checkout had changes before the run: "+changed)
	}
	if d.commit, err = d.commitOf(ctx, "HEAD"); err != nil {
		return nil, err
	}
	if head != "" {
		if asked, err := d.commitOf(ctx, head); err != nil || asked != d.commit {
			return nil, errors.New("the checkout is not at --head")
		}
	}
	d.reference, err = d.branch(ctx)
	return d, err
}

// Clean puts the checkout back to that commit, without moving a branch, and removes everything else in it, ignored files too.
func (d *Disposable) Clean(ctx context.Context) error {
	at, git, err := d.folders()
	if err != nil {
		return err
	}
	if !os.SameFile(d.at, at) || !os.SameFile(d.git, git) {
		return errors.New("the first run replaced the repository")
	}
	if err := d.mayClean(ctx); err != nil {
		return err
	}
	if now, err := d.branch(ctx); err != nil || now != d.reference {
		return whyNot(err, "the first run changed the branch")
	}
	if _, err := d.ask(ctx, "checkout", "--quiet", "--force", "--detach", d.commit); err != nil {
		return err
	}
	d.reference = ""
	if _, err := d.ask(ctx, "clean", "-ffdxq"); err != nil {
		return err
	}
	if left, err := d.changed(ctx, "--ignored"); err != nil || left != "" {
		return whyNot(err, "the checkout is not clean: "+left)
	}
	return nil
}

// folders looks at the checkout and its repository. Only a full clone will do: the .git of a linked worktree or a submodule
// is a file that leads to the repository of others.
func (d *Disposable) folders() (root, git fs.FileInfo, err error) {
	if root, err = os.Lstat(d.root); err != nil {
		return nil, nil, err
	}
	folder := filepath.Join(d.root, ".git")
	git, err = os.Lstat(folder)
	whole := err == nil && root.IsDir() && git.IsDir()
	for _, name := range []string{"HEAD", "index"} { // git would write through a link
		info, err := os.Lstat(filepath.Join(folder, name))
		whole = whole && err == nil && info.Mode().IsRegular()
	}
	if _, err := os.Lstat(filepath.Join(folder, "commondir")); !errors.Is(err, fs.ErrNotExist) || !whole {
		return nil, nil, errors.New("the folder is not a full clone")
	}
	return root, git, nil
}

// ask is git for exactly this repository and this folder, whatever the environment and the settings say.
func (d *Disposable) ask(ctx context.Context, args ...string) (string, error) {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })
	env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	return plain(ctx, d.root, env, "", append([]string{
		"--git-dir=" + filepath.Join(d.root, ".git"), "--work-tree=" + d.root, "--no-optional-locks",
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.sparseCheckout=false",
	}, args...)...)
}

func (d *Disposable) commitOf(ctx context.Context, name string) (string, error) {
	commit, err := d.ask(ctx, "rev-parse", "--verify", "--end-of-options", name+"^{commit}")
	return strings.TrimSpace(commit), err
}

// branch is the branch HEAD is on, "" for none.
func (d *Disposable) branch(ctx context.Context) (string, error) {
	name, err := d.ask(ctx, "rev-parse", "--symbolic-full-name", "HEAD")
	return strings.TrimPrefix(strings.TrimSpace(name), "HEAD"), err
}

// changed is the first file that differs from the commit, "" when none does.
func (d *Disposable) changed(ctx context.Context, more ...string) (string, error) {
	listed, err := d.ask(ctx, append([]string{"status", "--porcelain", "--untracked-files=all", "-z"}, more...)...)
	first, _, _ := strings.Cut(listed, "\x00")
	return first[min(len(first), len("XY ")):], err
}

// mayClean refuses a folder that holds more than the files of one commit, or in which git would not see a change.
func (d *Disposable) mayClean(ctx context.Context) error {
	top, err := d.ask(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if found, err := os.Stat(strings.TrimSuffix(top, "\n")); err != nil || !os.SameFile(d.at, found) {
		return whyNot(err, "the folder is not the top of its checkout")
	}
	if holdsHome(d.at) {
		return errors.New("the checkout holds the home folder")
	}
	files, err := d.ask(ctx, "ls-files", "--stage", "-v", "-z")
	if err != nil {
		return err
	}
	for entry := range strings.SplitSeq(strings.TrimSuffix(files, "\x00"), "\x00") { // "H 100644 <id> 0\t<path>"
		if strings.HasPrefix(entry, "S ") || entry != "" && 'a' <= entry[0] && entry[0] <= 'z' {
			return errors.New("git is told not to look at changes of a file (assume-unchanged, skip-worktree)")
		}
		if strings.HasPrefix(entry, "H 160000 ") {
			return errors.New("the checkout has submodules")
		}
	}
	return nil
}

// holdsHome says whether a folder is the home folder or one above it, as / is. A home that is not known counts as held.
func holdsHome(folder fs.FileInfo) bool {
	home, err := os.UserHomeDir()
	account, unknown := user.Current()
	if err != nil || unknown != nil {
		return true
	}
	for _, path := range []string{home, account.HomeDir} { // HOME may be another folder than the account's
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		for ; ; path = filepath.Dir(path) {
			if info, err := os.Stat(path); err == nil && os.SameFile(folder, info) {
				return true
			}
			if path == filepath.Dir(path) {
				break
			}
		}
	}
	return false
}

// whyNot is the error, or one with this text when there is none.
func whyNot(err error, text string) error {
	if err != nil {
		return fmt.Errorf("cannot look at the checkout: %w", err)
	}
	return errors.New(text)
}
