// Resolves the repository and commit for a command.
package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var (
	RepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	HeadPattern       = regexp.MustCompile(`^[0-9a-f]{40}$`)
	remoteSlugPattern = regexp.MustCompile(`[:/]([^/:]+)/([^/]+)$`)
)

type Target struct {
	Root, Repository, Head string
	Flags                  []string
}

func ResolveTarget(options Options) (Target, error) {
	if options.Repository != "" && !RepositoryPattern.MatchString(options.Repository) {
		return Target{}, fmt.Errorf("--repository must look like owner/name")
	}
	rootArg := options.Root
	if rootArg == "" {
		rootArg = "."
	}
	if rootArg == "~" || strings.HasPrefix(rootArg, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return Target{}, fmt.Errorf("cannot read the home directory: %w", err)
		}
		rootArg = filepath.Join(home, strings.TrimPrefix(rootArg, "~"))
	}
	rootArg, err := filepath.Abs(rootArg)
	if err != nil {
		return Target{}, fmt.Errorf("cannot read the checkout: %w", err)
	}
	if strings.IndexFunc(rootArg, unicode.IsControl) >= 0 {
		return Target{}, fmt.Errorf("checkout path contains control characters")
	}
	root := CheckoutRoot(rootArg)
	root, repo, err := resolveRepository(root, options)
	if err != nil {
		return Target{}, err
	}
	if root == "" && (repo == "" || options.Head == "") {
		return Target{}, fmt.Errorf("not a git repository: pass --root <repository>")
	}
	head := options.Head
	if head == "" {
		head, err = Git(root, "rev-parse", "HEAD")
		if err != nil {
			return Target{}, fmt.Errorf("the checkout has no commit yet: commit, or pass --head <full commit sha>")
		}
		head = strings.TrimSpace(head)
	}
	return finishTarget(options, rootArg, root, repo, head)
}

func resolveRepository(root string, options Options) (string, string, error) {
	repo := options.Repository
	if root != "" && repo != "" {
		origin, _ := Git(root, "remote", "get-url", "origin")
		found := RepositoryFromRemote(strings.TrimSpace(origin))
		if found == "" || !strings.EqualFold(found, repo) {
			if options.Head == "" {
				return "", "", fmt.Errorf("checkout is not a checkout of %s: pass --root <its checkout> or --head <full commit sha>", repo)
			}
			if options.Root == "" {
				root = ""
			}
		}
	}
	if repo == "" {
		if root == "" {
			// git -C "" would read the current directory's origin: a different repository than the one named.
			return "", "", fmt.Errorf("not a git repository: pass --root <repository>")
		}
		origin, gitErr := Git(root, "remote", "get-url", "origin")
		if gitErr != nil {
			return "", "", fmt.Errorf("cannot tell the GitHub repository from origin")
		}
		repo = RepositoryFromRemote(strings.TrimSpace(origin))
	}
	return root, repo, nil
}

func finishTarget(options Options, rootArg, root, repo, head string) (Target, error) {
	if !RepositoryPattern.MatchString(repo) {
		return Target{}, fmt.Errorf("--repository must look like owner/name")
	}
	if !HeadPattern.MatchString(head) {
		return Target{}, fmt.Errorf("--head must be a full commit sha (40 lowercase hex characters)")
	}
	flags := []string{}
	if options.Root != "" {
		flags = append(flags, "--root", rootArg)
	}
	if options.Repository != "" {
		flags = append(flags, "--repository", repo)
	}
	if options.Head != "" {
		flags = append(flags, "--head", head)
	}
	return Target{Root: root, Repository: repo, Head: head, Flags: flags}, nil
}

func CheckoutRoot(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return ""
	}
	root, err := Git(path, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(root)
}

func Git(root string, args ...string) (string, error) {
	return GitContext(CommandContext, root, args...)
}

func GitContext(ctx context.Context, root string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	command.WaitDelay = 250 * time.Millisecond
	output, err := command.Output()
	return string(output), err
}

func RepositoryFromRemote(remote string) string {
	match := remoteSlugPattern.FindStringSubmatch(strings.TrimSuffix(remote, ".git"))
	if len(match) == 3 {
		slug := match[1] + "/" + match[2]
		if RepositoryPattern.MatchString(slug) {
			return slug
		}
	}
	return ""
}

func (t Target) Command(words ...string) string {
	parts := append([]string{"ci-scope"}, words...)
	parts = append(parts, t.Flags...)
	for i := range parts {
		parts[i] = ShellQuote(parts[i])
	}
	return strings.Join(parts, " ")
}

func ShellQuote(text string) string {
	text = ScrubInstruction(text, ConfiguredSecrets())
	if text != "" && regexp.MustCompile(`^[A-Za-z0-9_./:=+-]+$`).MatchString(text) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", "'\\''") + "'"
}

func IsPushed(t Target) *bool {
	if t.Root == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(CommandContext, 5*time.Second)
	defer cancel()
	out, err := GitContext(ctx, t.Root, "branch", "-r", "--contains", t.Head)
	if err != nil {
		return nil
	}
	// The hooks' rule too (headOnRemote): in a single-branch clone a push leaves no tracking ref to find.
	pushed := strings.TrimSpace(out) != ""
	if !pushed {
		every, known := FetchesEveryBranch(ctx, t.Root)
		if !known {
			return nil
		}
		pushed = !every
	}
	return &pushed
}

// fetchesEveryBranch: every remote (a remote.<name>.<key> setting; remote.pushDefault names none)
// maps refs/heads/* into refs/remotes/, so a pushed branch has a tracking ref; elsewhere "no remote branch
// contains it" proves nothing. No remote at all: every (nothing can be on one). No answer in time: known is false.
func FetchesEveryBranch(ctx context.Context, root string) (every, known bool) {
	settings, err := GitContext(ctx, root, "config", "--get-regexp", `^remote\..+\.`)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && ctx.Err() == nil {
		return true, true // no remote at all: nothing can be on one
	}
	if err != nil || ctx.Err() != nil {
		return false, false
	}
	// Every remote must fetch all branches into tracking refs: one that does not (a single-branch clone, a bare
	// clone's worktree, refs/heads/*:refs/heads/*) may be the one pushed to, leaving nothing for --contains to find.
	full := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(settings), "\n") {
		key, value, _ := strings.Cut(line, " ")
		remote := strings.TrimPrefix(key[:max(strings.LastIndex(key, "."), 0)], "remote.")
		full[remote] = full[remote] || strings.HasSuffix(key, ".fetch") && strings.Contains(value, "refs/heads/*:refs/remotes/")
	}
	for _, every := range full {
		if !every {
			return false, true
		}
	}
	return true, true
}
