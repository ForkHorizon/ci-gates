// The gate list: the only place where a gate is registered.
package run

import (
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/agentdocs"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/fileroles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/protectedfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/testprotection"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/textduplicates"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/textforbidden"
)

// gates run inside this process instead of the commands of the check with the same id.
var gates = gate.Registry{
	protectedfiles.Gate{}, testprotection.Gate{},
	textforbidden.Gate{}, textduplicates.Gate{}, fileroles.Gate{}, agentdocs.Gate{},
}
