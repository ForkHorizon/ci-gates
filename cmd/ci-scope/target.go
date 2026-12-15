// Resolves the repository and commit for a command.
package main

import (
	"context"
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
	repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	headPattern       = regexp.MustCompile(`^[0-9a-f]{40}$`)
	remoteSlugPattern = regexp.MustCompile(`[:/]([^/:]+)/([^/]+)$`)
)

type target struct {
	root, repository, head string
	flags                  []string
}

func resolveTarget(options options) (target, error) {
	if options.repository != "" && !repositoryPattern.MatchString(options.repository) {
		return target{}, fmt.Errorf("--repository must look like owner/name")
	}
	rootArg := options.root
	if rootArg == "" {
		rootArg = "."
	}
	if rootArg == "~" || strings.HasPrefix(rootArg, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return target{}, fmt.Errorf("cannot read the home directory: %w", err)
		}
		rootArg = filepath.Join(home, strings.TrimPrefix(rootArg, "~"))
	}
	rootArg, err := filepath.Abs(rootArg)
	if err != nil {
		return target{}, fmt.Errorf("cannot read the checkout: %w", err)
	}
	if strings.IndexFunc(rootArg, unicode.IsControl) >= 0 {
		return target{}, fmt.Errorf("checkout path contains control characters")
	}
	root := checkoutRoot(rootArg)
	root, repo, err := resolveRepository(root, options)
	if err != nil {
		return target{}, err
	}
	if root == "" && (repo == "" || options.head == "") {
		return target{}, fmt.Errorf("not a git repository: pass --root <repository>")
	}
	head := options.head
	if head == "" {
		head, err = git(root, "rev-parse", "HEAD")
		if err != nil {
			return target{}, fmt.Errorf("the checkout has no commit yet: commit, or pass --head <full commit sha>")
		}
		head = strings.TrimSpace(head)
	}
	return finishTarget(options, rootArg, root, repo, head)
}

func resolveRepository(root string, options options) (string, string, error) {
	repo := options.repository
	if root != "" && repo != "" {
		origin, _ := git(root, "remote", "get-url", "origin")
		found := repositoryFromRemote(strings.TrimSpace(origin))
		if found == "" || !strings.EqualFold(found, repo) {
			if options.head == "" {
				return "", "", fmt.Errorf("checkout is not a checkout of %s: pass --root <its checkout> or --head <full commit sha>", repo)
			}
			if options.root == "" {
				root = ""
			}
		}
	}
	if repo == "" {
		if root == "" {
			// git -C "" would read the current directory's origin: a different repository than the one named.
			return "", "", fmt.Errorf("not a git repository: pass --root <repository>")
		}
		origin, gitErr := git(root, "remote", "get-url", "origin")
		if gitErr != nil {
			return "", "", fmt.Errorf("cannot tell the GitHub repository from origin")
		}
		repo = repositoryFromRemote(strings.TrimSpace(origin))
	}
	return root, repo, nil
}

func finishTarget(options options, rootArg, root, repo, head string) (target, error) {
	if !repositoryPattern.MatchString(repo) {
		return target{}, fmt.Errorf("--repository must look like owner/name")
	}
	if !headPattern.MatchString(head) {
		return target{}, fmt.Errorf("--head must be a full commit sha (40 lowercase hex characters)")
	}
	flags := []string{}
	if options.root != "" {
		flags = append(flags, "--root", rootArg)
	}
	if options.repository != "" {
		flags = append(flags, "--repository", repo)
	}
	if options.head != "" {
		flags = append(flags, "--head", head)
	}
	return target{root: root, repository: repo, head: head, flags: flags}, nil
}

func checkoutRoot(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return ""
	}
	root, err := git(path, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(root)
}

func git(root string, args ...string) (string, error) {
	return gitContext(commandContext, root, args...)
}

func gitContext(ctx context.Context, root string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	command.WaitDelay = 250 * time.Millisecond
	output, err := command.Output()
	return string(output), err
}

func repositoryFromRemote(remote string) string {
	match := remoteSlugPattern.FindStringSubmatch(strings.TrimSuffix(remote, ".git"))
	if len(match) == 3 {
		slug := match[1] + "/" + match[2]
		if repositoryPattern.MatchString(slug) {
			return slug
		}
	}
	return ""
}

func (t target) command(words ...string) string {
	parts := append([]string{"ci-scope"}, words...)
	parts = append(parts, t.flags...)
	for i := range parts {
		parts[i] = shellQuote(parts[i])
	}
	return strings.Join(parts, " ")
}

func shellQuote(text string) string {
	text = scrubInstruction(text, configuredSecrets())
	if text != "" && regexp.MustCompile(`^[A-Za-z0-9_./:=+-]+$`).MatchString(text) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", "'\\''") + "'"
}
