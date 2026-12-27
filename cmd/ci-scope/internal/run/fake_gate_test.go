// A gate that does what a test says, and a listener for the "@@activity" lines.
package run

import (
	"bytes"
	"context"
	"sync"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

type lines struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *lines) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(line)
}

type fakeGate struct {
	id  string
	run func(in gate.Input) result.Result
}

func (g fakeGate) ID() string                                         { return g.id }
func (g fakeGate) Run(_ context.Context, in gate.Input) result.Result { return g.run(in) }

func passing(id string) fakeGate {
	return fakeGate{id, func(gate.Input) result.Result { return result.Result{ID: id, Status: result.Passed} }}
}
