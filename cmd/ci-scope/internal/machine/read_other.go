//go:build !darwin

// Only a Mac is read.
package machine

import "context"

// Read says that nothing is known.
func Read(context.Context) Reading {
	return Reading{Memory: Unknown, Display: Unknown, Screen: Unknown}
}
