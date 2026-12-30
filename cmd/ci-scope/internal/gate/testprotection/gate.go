// The check inside a run: the findings as one result, and the request to the owner.
package testprotection

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const reasonVariable = "CI_SCOPE_TEST_EDIT_REASON"

// limit is how long the check could run as a command; git can hang in a filter of the project.
const limit = 30 * time.Minute

// Gate is the check test-protection.
type Gate struct{ limit time.Duration } // 0 is the usual limit

// ID is the check's id.
func (Gate) ID() string { return "test-protection" }

// Run names every edit that can weaken the tests and that the owner has not approved. A local run then opens the owner's
// request for the edits to existing tests, when the author gave a reason; the pull request check never opens one.
func (g Gate) Run(ctx context.Context, in gate.Input) result.Result {
	limited, cancel := context.WithTimeout(ctx, cmp.Or(g.limit, limit))
	defer cancel()
	findings, edits, err := Scan{
		Root:     in.Root,
		Changes:  gitfiles.Changes{Committed: in.Mode == gate.Committed, Base: in.Base, Head: in.Head},
		Approved: in.ApprovedTests, ConfigApproved: in.Approved,
	}.Run(limited)
	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("git did not end in %s", cmp.Or(g.limit, limit))
	}
	lines := make([]string, 0, len(findings))
	for _, finding := range findings {
		lines = append(lines, finding.line())
	}
	found := gate.Found(g.ID(), lines, err)
	// The output that is kept can lack the edit of a test, so all findings count, and one that blocks the commit is named.
	// A line that is cut stops the commit too, as in Python.
	all, kept := result.NewDigest(strings.Join(lines, "\n"), g.ID()), result.NewDigest(gate.Output(lines), g.ID())
	found.Deferred = all.OnlyRunnerConfig() && kept.OnlyRunnerConfig()
	if all.HasOther() && !kept.HasOther() {
		found.Detail = all.Line()
	}
	if in.Event == gate.Local && len(edits) > 0 {
		found.Detail = strings.TrimRightFunc(found.Detail, result.IsSpace) + " | " + ask(ctx, in, edits)
	}
	return found
}

// ask opens the request and says what to do next.
func ask(ctx context.Context, in gate.Input, edits []Item) string {
	reason := result.Strip(os.Getenv(reasonVariable))
	if reason == "" {
		return "to ask the owner set " + reasonVariable + "='why the tests change'"
	}
	items := make([]gate.TestEdit, 0, len(edits))
	for _, edit := range edits {
		items = append(items, gate.TestEdit(edit))
	}
	number, err := in.OpenRequest(ctx, items, reason)
	if err != nil {
		return "could not ask the owner: " + err.Error()
	}
	return fmt.Sprintf("request #%d: owner approves in the Inbox, then commit again", number)
}
