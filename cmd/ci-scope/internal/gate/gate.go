// Package gate owns what an in-process gate is: its interface, its input and the registry a run looks gates up in.
package gate

import (
	"context"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Gate is a check that runs inside this process.
type Gate interface {
	ID() string
	Run(ctx context.Context, in Input) result.Result
}

// Registry is the gates of a run. They are listed in internal/run/gates.go and nowhere else.
type Registry []Gate

// Run gives the result of the check with this id: of the registered gate, or of the check's commands if there is none.
func (r Registry) Run(ctx context.Context, id string, in Input, commands func(context.Context) result.Result) result.Result {
	for _, registered := range r {
		if registered.ID() == id {
			return registered.Run(ctx, in)
		}
	}
	return commands(ctx)
}
