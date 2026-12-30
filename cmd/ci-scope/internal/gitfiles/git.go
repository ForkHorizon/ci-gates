// Package gitfiles reads a project through git: the commits a check compares and the lines they add. File contents
// are bytes of any encoding here; nothing is decoded.
package gitfiles

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Changes is what a check looks at: the commits Base and Head, or the working tree against Base (HEAD when empty).
type Changes struct {
	Committed  bool
	Base, Head string
}

// Revision is the argument of git diff for these changes.
func (c Changes) Revision() string {
	if c.Committed {
		return c.Base + "..." + c.Head
	}
	return c.Old()
}

// Old is the commit that has the files as they were.
func (c Changes) Old() string {
	return cmp.Or(c.Base, "HEAD")
}

// Git is a git command's output; a path in the arguments is that file, never a pattern such as [id].ts. A failure is
// worded as git words it. In a hook git looks at the project's own index, as for a check that runs as a command.
func Git(ctx context.Context, root string, args ...string) (string, error) {
	return run(ctx, root, nil, "", args...)
}

// inherited is Git with the variables of a hook. Python asked the first questions of a run with them, and only them.
func inherited(ctx context.Context, root string, args ...string) (string, error) {
	return with(ctx, root, os.Environ(), "", args...)
}

func run(ctx context.Context, root string, env []string, stdin string, args ...string) (string, error) {
	return with(ctx, root, append(withoutHook(), env...), stdin, args...)
}

func with(ctx context.Context, root string, env []string, stdin string, args ...string) (string, error) {
	env = slices.DeleteFunc(env, func(entry string) bool { // `git --glob-pathspecs commit` gives them to its hook, and git
		name, _, _ := strings.Cut(entry, "=") // refuses them beside the option
		return strings.HasPrefix(name, "GIT_") && strings.HasSuffix(name, "_PATHSPECS")
	})
	options := []string{"--literal-pathspecs"}
	if paths := slices.Index(args, "--"); paths >= 0 && paths < len(args)-1 {
		// On a Mac git composes the letters of a path it is given, and then misses a file named with decomposed ones.
		options = append(options, "-c", "core.precomposeunicode=false")
	}
	return plain(ctx, root, env, stdin, append(options, args...)...)
}

// hookVariables is what git sets for a hook (`git rev-parse --local-env-vars`). Inherited by a check, these point every
// git call in it at the hook's repository or index instead of the check's own folder.
var hookVariables = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_DIR", "GIT_GRAFT_FILE", "GIT_IMPLICIT_WORK_TREE",
	"GIT_INDEX_FILE", "GIT_INTERNAL_SUPER_PREFIX", "GIT_NO_REPLACE_OBJECTS", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX",
	"GIT_REPLACE_REF_BASE", "GIT_SHALLOW_FILE", "GIT_WORK_TREE",
}

// FromHook says whether git sets this variable for a hook.
func FromHook(variable string) bool { return slices.Contains(hookVariables, variable) }

// withoutHook is the environment without the variables git sets for a hook.
func withoutHook() []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return FromHook(name)
	})
}

// plain is git with this environment and no options but the given ones.
func plain(ctx context.Context, root string, env []string, stdin string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	command.WaitDelay = 10 * time.Second // a busy machine closes the pipe late, and that must not fail a check
	command.Env = append(env, "GIT_DIFF_OPTS=")
	command.Stdin = strings.NewReader(stdin)
	output, err := command.Output()
	var failed *exec.ExitError
	if !errors.As(err, &failed) {
		return string(output), err
	}
	message := strings.TrimSpace(string(failed.Stderr))
	if !failed.Exited() {
		letEnd(ctx, failed)
		if message != "" {
			return "", errors.New(message)
		}
	}
	if message != "" {
		return "", refusal(message)
	}
	return "", silentError{failed}
}

// letEnd is called when a signal ended git. Ctrl-C and the agent send theirs to this process as well, which may notice only
// after git is gone: it gets the time to end, or it would report a failure that is none. Any other signal, such as the
// SIGKILL of a cancelled run, was for git alone.
func letEnd(ctx context.Context, git *exec.ExitError) {
	switch signalOf(git) {
	case syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP:
		select {
		case <-ctx.Done(): // this process has noticed: `ci-scope gate` ends by itself then
		case <-time.After(30 * time.Second): // a busy Mac is slow
		}
	}
}

// signalOf is the signal that ended a process, 0 when it exited.
func signalOf(ended *exec.ExitError) syscall.Signal {
	if status, ok := ended.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return status.Signal()
	}
	return 0
}

// Tree is the project's files at one moment, as git keeps them.
type Tree struct {
	id  string
	env []string // where git finds a tree that is not in the project's own objects
}

// At is the tree of a commit.
func At(commit string) Tree { return Tree{id: commit} }

// File is a file of the tree; a link is the path it leads to and a submodule the commit it points to. Only a path the
// tree does not have is not found: an object git cannot read is an error, or a change nobody saw would pass.
func (t Tree) File(ctx context.Context, root, path string) (content string, found bool, err error) {
	entry, err := run(ctx, root, t.env, "", "ls-tree", "--full-tree", "-z", t.id, "--", path)
	fields := strings.Fields(entry) // "100644 blob <id>\t<path>"
	if err != nil || len(fields) < 3 || fields[1] == "tree" {
		return "", false, err
	}
	if fields[1] == "commit" {
		return "Subproject commit " + fields[2] + "\n", true, nil
	}
	content, err = run(ctx, root, t.env, "", "cat-file", "blob", fields[2])
	return content, err == nil, err
}

// Files are the tree's regular files that are wanted, by path.
func (t Tree) Files(ctx context.Context, root string, wanted func(path string) bool) (map[string]string, error) {
	listed, err := run(ctx, root, t.env, "", "ls-tree", "--full-tree", "-r", "-z", t.id)
	if err != nil {
		return nil, err
	}
	var paths []string
	var ids strings.Builder
	for entry := range strings.SplitSeq(listed, "\x00") {
		about, path, _ := strings.Cut(entry, "\t") // "100644 blob <id>"
		if strings.HasPrefix(about, "100") && wanted(path) {
			paths = append(paths, path)
			ids.WriteString(strings.Fields(about)[2] + "\n")
		}
	}
	rest, err := run(ctx, root, t.env, ids.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, path := range paths {
		var id, kind string
		var size int
		head, content, _ := strings.Cut(rest, "\n")
		if _, err := fmt.Sscan(head, &id, &kind, &size); err != nil || size >= len(content) {
			return nil, fmt.Errorf("git cannot read %s: %s", path, head)
		}
		files[path], rest = content[:size], content[size+1:]
	}
	return files, nil
}
