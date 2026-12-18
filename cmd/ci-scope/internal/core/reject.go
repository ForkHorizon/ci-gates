// A server refusal that retrying cannot fix.
package core

import (
	"regexp"
)

// rejectedError is a 4xx the server will keep giving: retrying cannot help, the owner has to act.
type rejectedError struct{ message string }

func (e rejectedError) Error() string { return e.message }

var serverErrorCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,59}$`)
