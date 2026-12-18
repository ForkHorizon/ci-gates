// Holds the polling services and clock used by wait.
package main

import (
	"context"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

type waitClock struct {
	now   func() time.Time
	sleep func(time.Duration)
}
type waitServices struct {
	clock   waitClock
	poll    func(time.Duration) (core.Verdict, map[string]any, error)
	restart func(context.Context)
}
