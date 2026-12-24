// Tests which of a gate and a check's commands a run uses.
package gate

import (
	"context"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

type fakeGate struct{ id string }

func (g fakeGate) ID() string { return g.id }

func (g fakeGate) Run(_ context.Context, in Input) result.Result {
	return result.Result{ID: g.id, Status: result.Passed, Detail: "gate in " + in.Root}
}

func TestARegisteredGateRunsInsteadOfTheCommands(t *testing.T) {
	t.Parallel()
	registry := Registry{fakeGate{"file-roles"}, fakeGate{"protected-files"}}
	for id, want := range map[string]struct {
		detail   string
		commands int
	}{
		"protected-files":  {"gate in /repo", 0},
		"file-roles":       {"gate in /repo", 0},
		"code-linter":      {"commands", 1},
		"protected-files2": {"commands", 1},
	} {
		ran := 0
		got := registry.Run(t.Context(), id, Input{Root: "/repo"}, func(context.Context) result.Result {
			ran++
			return result.Result{ID: id, Detail: "commands"}
		})
		if got.ID != id || got.Detail != want.detail || ran != want.commands {
			t.Errorf("%s: %+v, commands ran %d times", id, got, ran)
		}
	}
}
