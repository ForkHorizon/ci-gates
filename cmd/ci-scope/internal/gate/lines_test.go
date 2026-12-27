// The result and the activity of a gate that prints finding lines.
package gate_test

import (
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

func TestTheResultIsMadeFromTheEndOfALongOutput(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("x.ts", "// Runs.\n"+strings.Repeat("let a: any\n", 1000))
	got := r.run(forbidden.gate, worktree)
	if got.Status != result.Failed || strings.Contains(got.Detail, "x.ts:2 ") || !strings.HasSuffix(got.Detail, " more)") {
		t.Errorf("%+v", got)
	}
}

func TestTheActivityOfAGate(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	for number := range 45 {
		r.write("f"+string(rune('A'+number/10))+string(rune('0'+number%10))+".md", "")
		r.write("d/n"+string(rune('A'+number/10))+string(rune('0'+number%10))+".py", "''' '''\n")
	}
	var sent []map[string]any
	in := gate.Input{Root: r.root, Activity: func(event map[string]any) { sent = append(sent, event) },
		Project: gitfiles.NewProject(t.Context(), r.root, nil, worktree)}
	roles.gate.Run(t.Context(), in)
	if len(sent) != 24 { // the first, every second and the last of 45
		t.Fatalf("%d events: %v", len(sent), sent)
	}
	if first := sent[0]; first["step"] != "read" || first["current"] != 1 || first["total"] != 45 || first["detail"] != "nA0.py" {
		t.Errorf("the first event is %v", first)
	}
	if last := sent[23]; last["current"] != 45 || last["detail"] != "nE4.py" {
		t.Errorf("the last event is %v", last)
	}
}
