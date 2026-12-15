// Holds the polling services and clock used by wait.
package main

import (
	"context"
	"time"
)

type waitClock struct {
	now   func() time.Time
	sleep func(time.Duration)
}
type waitServices struct {
	clock   waitClock
	poll    func(time.Duration) (verdict, map[string]any, error)
	restart func(context.Context)
}
