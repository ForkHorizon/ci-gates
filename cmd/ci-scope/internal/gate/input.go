// What a gate is told about the run.
package gate

import (
	"context"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

// What a run looks at, and what started it.
const (
	Worktree  = "worktree"  // the files on disk
	Committed = "committed" // the commits Base and Head

	Local       = "local"
	PullRequest = "pull_request"
)

// File is a path with the fingerprint of its content, nil for a deleted file.
type File struct {
	Path        string  `json:"path"`
	Fingerprint *string `json:"fingerprint"`
}

// Input is all a gate may know of the run. Later tasks add fields and never remove one.
type Input struct {
	Root       string
	Files      []string // git's file list, relative to the repository
	Base, Head string
	Mode       string // Worktree or Committed
	Event      string // Local or PullRequest
	Hook       bool

	Config        map[string]any // the server's project config, as decoded JSON
	Baseline      []File         // the protected files as the owner saved them
	Approved      []File         // contents the owner approved for pull requests that are not merged yet
	ApprovedTests []File         // edits to existing tests the owner approved

	Project *gitfiles.Project // Files and the changes, read once for all gates

	// Of the check, from its checkspec.Spec.
	Ignore   []string // the owner's patterns of paths to leave out
	MinLines int      // the shortest copy that is reported

	Activity func(event map[string]any) // sends one "@@activity" event
	// OpenRequest asks the owner to approve edits to existing tests and returns the number of the request. Only a Local
	// run may ask.
	OpenRequest func(ctx context.Context, edits []TestEdit, reason string) (int64, error)
}
