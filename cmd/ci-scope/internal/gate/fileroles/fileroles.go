// Package fileroles wants a header comment in every new source file, so that a list of the files explains the project. It
// is a port of scripts/file_roles.py (task 270).
package fileroles

import (
	"context"
	"path"
	"slices"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var (
	extensions     = []string{".swift", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cs", ".java", ".kt", ".kts", ".go", ".py"}
	skippedFolders = []string{".git", "node_modules", "vendor", "Pods", "build", "dist", "out", "target", "obj", "bin"}
	withoutHeader  = []string{"__init__.py", "__main__.py"}
)

// Gate is the check file-roles.
type Gate struct{}

// ID is the check's id.
func (Gate) ID() string { return "file-roles" }

// Run looks at the added files.
func (g Gate) Run(_ context.Context, in gate.Input) result.Result {
	findings, err := check(in)
	return gate.Found(g.ID(), findings, err)
}

func check(in gate.Input) ([]string, error) {
	listed, err := in.Project.Files()
	if err != nil {
		return nil, err
	}
	added, err := in.Project.New()
	if err != nil {
		return nil, err
	}
	var sources []gitfiles.File
	for _, file := range listed {
		if _, isNew := added[file.Name]; isNew && slices.Contains(extensions, file.Ext()) && !file.Below(skippedFolders) {
			sources = append(sources, file)
		}
	}
	if sources, err = in.Project.Regular(sources); err != nil {
		return nil, err
	}
	var findings []string
	for file := range in.Each("read", sources) {
		text, err := in.Project.Read(file)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(withoutHeader, path.Base(file.Name)) && !isGenerated(text) && roleOf(gitfiles.Ext(file.Name), text) == "" {
			findings = append(findings, file.Name+":1  missing-file-header  new file needs a one-line header comment")
		}
	}
	return findings, nil
}
