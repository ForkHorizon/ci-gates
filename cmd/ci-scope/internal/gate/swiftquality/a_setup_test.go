// Sorts first: see gittest.Setup.
package swiftquality

import (
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gittest"
)

func TestACommitStartsNoWorkInTheBackground(t *testing.T) { gittest.Setup(t) }
