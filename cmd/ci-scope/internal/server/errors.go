// The errors a run tells apart.
package server

import "strings"

// Kind says what a run does with a failure.
type Kind int

const (
	Failed        Kind = iota // the run ends with exit 2, in a git hook too
	NotRegistered             // a git hook stays silent
	Unavailable               // a git hook skips with a message
)

// Error is every error of this package.
type Error struct {
	Kind       Kind
	Message    string
	restarting bool // the server may be back in a moment: a read is asked again
}

func (e *Error) Error() string { return e.Message }

// plain keeps a nil *Error from becoming a non-nil error.
func plain(err *Error) error {
	if err == nil {
		return nil
	}
	return err
}

// stopped by the caller: never "unavailable", which would let a git hook pass.
func stopped() *Error { return &Error{Message: "stopped while waiting for the CI Scope server"} }

func invalidReply(path string) *Error {
	route, _, _ := strings.Cut(path, "?")
	return &Error{Message: "the CI Scope server sent an invalid reply for " + route}
}
