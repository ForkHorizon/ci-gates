// One command of a check and one run of it.
package schedule

import (
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
)

// ran is one run of a command and what it counted.
type ran struct {
	command.Outcome
	done, skipped, expected int
	skips                   int // subtests too
	names                   *teststep.Names
}

// stepOf is one command of a check.
type stepOf struct {
	check Check
	at    int
	plan  *teststep.Plan
}
