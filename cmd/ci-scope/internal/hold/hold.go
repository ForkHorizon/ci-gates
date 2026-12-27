// Package hold holds a heavy command back while memory is short or the Mac is hot (task 262).
package hold

import (
	"context"
	"time"
)

// Wait is called before a heavy command starts and returns when it may. Until task 262 nothing is held.
func Wait(_ context.Context, _ string, _ int) (reason string, held time.Duration) { return "", 0 }
