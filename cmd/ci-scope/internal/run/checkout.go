// What a run asks the project's checkout: its root, repository, files, base commit and GitHub Actions workflows.
package run

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/server"
)

type checkout struct {
	root       string
	files      []string // all that git tracks or would add
	base, head string
	repository string // owner/name
}

// look asks git about the checkout, the base at the same time as the files.
func look(ctx context.Context, opts Options) (checkout, error) {
	project := checkout{base: opts.Base, head: opts.Head}
	var baseErr error
	var asking sync.WaitGroup
	if opts.Event != gate.PullRequest {
		project.head = "HEAD"
		asking.Go(func() {
			var found string
			found, baseErr = gitfiles.Ask(ctx, opts.Root, "merge-base", "HEAD", "origin/main")
			project.base = cmp.Or(found, "HEAD")
		})
	}
	root, err := rootOf(ctx, opts.Root)
	if err == nil { // no list, no run: every gate would pass on an empty one
		project.root = root
		project.files, err = gitfiles.Listed(ctx, root, nil)
	}
	asking.Wait()
	return project, cmp.Or(err, baseErr)
}

// rootOf is the top folder of the repository, without links.
func rootOf(ctx context.Context, given string) (string, error) {
	top, err := gitfiles.Ask(ctx, given, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(cmp.Or(top, given))
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil { // else it is not there, and git says so
		root = resolved
	}
	return root, nil
}

// repositoryOf is owner/name: the flag's, or that of the origin remote.
func repositoryOf(ctx context.Context, opts Options) (string, error) {
	if opts.Repository != "" {
		return opts.Repository, nil
	}
	// Git refuses a folder it cannot enter as it refuses one without a remote, which a hook lets through.
	if _, err := os.Stat(cmp.Or(opts.Root, ".") + "/."); err != nil {
		return "", err
	}
	remote, err := gitfiles.Ask(ctx, opts.Root, "remote", "get-url", "origin")
	if err != nil {
		return "", err
	}
	if repository := core.RepositoryFromRemote(strings.TrimSpace(remote)); repository != "" {
		return repository, nil
	}
	return "", &server.Error{Kind: server.NotRegistered, Message: "cannot tell the GitHub repository from the origin remote"}
}

// legacyGates fails every *.yml and *.yaml directly in .github/workflows, whatever it contains or is: a tracked ci.yml can
// lie on the Mac's disk as CI.YML, or be hidden by a folder of the same name. A project without one gets no item.
func legacyGates(root string) ([]result.Result, error) {
	const folder = ".github/workflows/"
	entries, err := os.ReadDir(filepath.Join(root, folder))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []string
	for _, entry := range entries {
		if ending := strings.ToLower(filepath.Ext(entry.Name())); ending == ".yml" || ending == ".yaml" {
			found = append(found, folder+entry.Name())
		}
	}
	if found == nil {
		return nil, nil
	}
	slices.Sort(found)
	detail := "remove " + strings.Join(found, ", ") + " (GitHub Actions is not used: CI Scope is the only check)"
	return []result.Result{{ID: "legacy-gates", Status: result.Failed, Detail: detail}}, nil
}
