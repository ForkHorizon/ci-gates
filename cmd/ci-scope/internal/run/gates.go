// The gate list: the only place where a gate is registered.
package run

import "github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"

// gates run inside this process instead of the commands of the check with the same id.
var gates = gate.Registry{}
