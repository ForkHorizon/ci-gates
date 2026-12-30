// Sorts first: see gittest.Setup.
package testprotection

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gittest"
)

func TestACommitStartsNoWorkInTheBackground(t *testing.T) {
	gittest.Setup(t)
	r := newRepo(t, nil)
	command := exec.Command("git", "-C", r.root, "commit", "-q", "--allow-empty", "-m", "c")
	command.Env = append(os.Environ(), "GIT_TRACE=1")
	if trace, err := command.CombinedOutput(); err != nil || strings.Contains(string(trace), "maintenance") {
		t.Errorf("%v\n%s", err, trace)
	}
}
