// Building the binary of a commit, as scripts/install_hooks.py builds it, and removing the binaries of old ones.
package upgrade

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

const keptVersions = 5

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// headOf is the commit of a clean copy; files that no commit has must not get into a binary named after one.
func headOf(ctx context.Context, gates string) (string, error) {
	changed, err := gitfiles.Git(ctx, gates, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", fmt.Errorf("cannot read the ci-gates copy %s: %w", gates, err)
	}
	if changed != "" {
		return "", fmt.Errorf("the ci-gates copy %s has changes that are not committed; not building from it", gates)
	}
	head, err := gitfiles.Git(ctx, gates, "rev-parse", "--verify", "HEAD^{commit}")
	if head = strings.TrimSpace(head); err != nil || !fullSHA.MatchString(head) {
		return "", fmt.Errorf("the ci-gates copy %s has no commit checked out: %w", gates, cmp.Or(err, errors.New(head)))
	}
	return head, nil
}

// sameCommit refuses a copy that is no longer as headOf found it: the agent moves the copy to its pin when it starts.
func sameCommit(ctx context.Context, gates, sha string) error {
	if now, err := headOf(ctx, gates); err != nil || now != sha {
		return errors.Join(fmt.Errorf("the ci-gates copy %s changed during the upgrade; run it again", gates), err)
	}
	return nil
}

func (s store) binary(sha string) string { return filepath.Join(s.bin, sha, "ci-scope") }

// build makes sure the binary of this commit exists. It gets its final name only when it is complete and works.
func (s store) build(ctx context.Context, gates, sha string) (err error) {
	if usable(ctx, s.binary(sha)) == nil {
		return nil
	}
	leftovers, err := filepath.Glob(filepath.Join(s.bin, ".build.*")) // of a killed build
	if err != nil {
		return err
	}
	for _, folder := range leftovers {
		if err := os.RemoveAll(folder); err != nil {
			return err
		}
	}
	folder, err := os.MkdirTemp(s.bin, ".build.") // never the same: the go of a killed upgrade may still be writing to its own
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(folder)) }()
	partial := filepath.Join(folder, "ci-scope")
	command := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", "-X main.installMarker="+marker, "-o", partial, "./cmd/ci-scope")
	command.Dir = gates
	command.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return gitfiles.FromHook(name)
	})
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("could not build the Go ci-scope CLI; install Go and retry: %w\n%s", err, bytes.TrimSpace(output))
	}
	if err := os.Chmod(partial, 0o755); err != nil {
		return err
	}
	if err := usable(ctx, partial); err != nil {
		return fmt.Errorf("the ci-scope built from %s does not work: %w", gates, err)
	}
	if err := sameCommit(ctx, gates, sha); err != nil { // the name would promise the code of another commit
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.binary(sha)), 0o755); err != nil {
		return err
	}
	return os.Rename(partial, s.binary(sha))
}

// usable says whether the file is our binary and has the `check` that the hooks start.
func usable(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute) // a busy Mac starts a new binary slowly
	defer cancel()
	command := exec.CommandContext(ctx, path)
	command.Env = append(os.Environ(), "CI_SCOPE_INSTALL_CHECK=1")
	output, err := command.Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(output)) != marker {
		return errors.New("it does not print the marker of CI Scope")
	}
	command = exec.CommandContext(ctx, path, "check", "--help")
	command.Env = append(os.Environ(), "CI_SCOPE_INSTALL_CHECK=")
	if err := command.Run(); err != nil {
		return fmt.Errorf("it has no check command: %w", err)
	}
	return nil
}

// prune removes the oldest versions over the limit, but none that the hooks, the rollback or the agent uses.
func (s store) prune(plist string) error {
	current, saved, err := s.sets()
	if err != nil {
		return err
	}
	// Read as plain bytes, in which a commit looks the same in the XML and the binary form.
	pinned, err := os.ReadFile(plist)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	used := current["ci-scope"].link + "\n" + saved["ci-scope"].link + "\n" + string(pinned)
	entries, err := os.ReadDir(s.bin)
	if err != nil {
		return err
	}
	var versions []fs.FileInfo
	for _, entry := range entries {
		if !entry.IsDir() || !fullSHA.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		versions = append(versions, info)
	}
	slices.SortFunc(versions, func(a, b fs.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	over := len(versions) - keptVersions
	for _, version := range versions {
		if over <= 0 {
			break
		}
		if strings.Contains(used, version.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.bin, version.Name())); err != nil {
			return err
		}
		over--
	}
	return nil
}
