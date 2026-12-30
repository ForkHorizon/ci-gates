// A git that never ends.
package testprotection

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// The filter waits for the end of its git, which waits for the filter: only the limit ends them, however short it is.
func TestAGitThatHangsFailsTheCheckAndNotTheRun(t *testing.T) {
	r := editedRepo(t, map[string]string{".gitattributes": "* filter=hang\n"})
	r.git("config", "filter.hang.clean", "while kill -0 $PPID 2>/dev/null; do sleep 0.1; done")
	run, cancel := context.WithTimeout(t.Context(), time.Minute) // without the limit the test would hang
	defer cancel()
	in := gate.Input{Root: r.root, Base: "base", Mode: gate.Worktree, Event: gate.Local}
	const detail = "test-protection: git did not end in "
	if got := (Gate{limit: time.Second}).Run(run, in); got.Status != result.Failed || got.Detail != detail+"1s" {
		t.Errorf("%+v", got)
	}
	if run.Err() != nil {
		t.Error("only the end of the run ended it")
	}
	cancel()
	if got := (Gate{}).Run(run, in); got.Status != result.Failed || strings.HasPrefix(got.Detail, detail) {
		t.Errorf("a stopped run: %+v", got)
	}
}
