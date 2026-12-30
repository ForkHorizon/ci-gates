// Sorts first: see gittest.Setup.
package gate

import (
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gittest"
)

func TestGitIsSetUpForTheTestsAfterThis(t *testing.T) { gittest.Setup(t) }
