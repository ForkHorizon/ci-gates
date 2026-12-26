// Package hold is the place where a heavy command waits for its turn on this machine.
package hold

import (
	"context"
	"time"
)

// Wait is called before a heavy command starts and returns when it may. Until task 262 nothing is held.
func Wait(_ context.Context, _ string, _ int) (reason string, held time.Duration) { return "", 0 }
