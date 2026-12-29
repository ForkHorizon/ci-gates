// Git in the prepared clones, which it only reads, and the checkouts made from them.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// neutral is a git without the owner's settings, hooks and network.
var neutral = []string{
	"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file",
	"GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0",
}

// repository is one of the compared ones.
type repository struct {
	name, slug string
	clone      *clone
	known      fixture
}

// clone is a repository somebody prepared.
type clone struct {
	path       string
	mergesOnce sync.Once
	merges     map[string][]string // the first parents of the merges that have a commit as another parent
}

func git(ctx context.Context, folder string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-C", folder}, args...)...)
	command.Env = append([]string{"PATH=" + os.Getenv("PATH")}, neutral...)
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(output), nil
}

func (c *clone) ask(ctx context.Context, args ...string) (string, error) {
	output, err := git(ctx, c.path, args...)
	return strings.TrimSpace(output), err
}

// commit is the full name of a commit, "" when the clone does not have it.
func (c *clone) commit(ctx context.Context, revision string) string {
	found, err := c.ask(ctx, "rev-parse", "--verify", "--quiet", revision+"^{commit}")
	if err != nil {
		return ""
	}
	return found
}

// checkout makes a repository of its own with the commit in it, and not a worktree of the clone: a worktree shares the
// config, branches and tags, so a test step that sets one would change the clone and the side after it. The objects are
// borrowed: git adds none there, but it may set the time of an object file whose content a side writes again. Both run paths take the base of a local run from origin/main,
// which here is the base of the pull request, also when the clone's own branch has the commit by now.
func (c *clone) checkout(ctx context.Context, path string, u unit) error {
	objects, err := c.ask(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return err
	}
	shallow, err := c.ask(ctx, "rev-parse", "--path-format=absolute", "--git-path", "shallow")
	if err != nil {
		return err
	}
	own, last := path, []string{"checkout", "--quiet", "--detach", u.head}
	if u.mode.linked {
		own, last = filepath.Join(filepath.Dir(path), ".repository"), []string{"worktree", "add", "--quiet", "--detach", path, u.head}
	}
	if err := os.MkdirAll(own, 0o700); err != nil {
		return err
	}
	if _, err := git(ctx, own, "init", "--quiet", "--template="); err != nil {
		return err
	}
	info := filepath.Join(own, ".git", "objects", "info")
	if err := os.MkdirAll(info, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return err
	}
	if cut, err := os.ReadFile(shallow); err == nil { // where the history of a shallow clone ends
		if err := os.WriteFile(filepath.Join(own, ".git", "shallow"), cut, 0o600); err != nil {
			return err
		}
	}
	for _, args := range [][]string{
		// Not the clone's own address, which may hold a password.
		{"config", "remote.origin.url", "https://ci-scope-compare.invalid/" + u.repo.slug + ".git"},
		{"config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"},
		{"update-ref", "refs/remotes/origin/main", u.base},
		{"config", "user.name", "compare"}, // for the commit of a hook
		{"config", "user.email", "compare@ci-scope-compare.invalid"},
		last,
	} {
		if _, err := git(ctx, own, args...); err != nil {
			return err
		}
	}
	if u.mode.staged {
		_, err = git(ctx, path, "reset", "--soft", u.base)
	}
	return err
}
