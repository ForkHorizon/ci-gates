// A command that only lists tests, before the command that runs them.
package command

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

const (
	maxListing  = 32 << 20         // bytes of both outputs together
	listingTime = 10 * time.Minute // cargo, swift and xcodebuild build the tests first
)

// List runs a shell script that lists the tests of a command, in the environment of that command, so the command uses again
// what the listing built. It gives the script's stdout too; its lines and its kept output are those of stderr. What it
// leaves running is killed: the command that follows builds in the same folder.
func List(ctx context.Context, spec Spec, script string) (outcome Outcome, stdout string) {
	spec.Env, spec.Argv = environment(spec, os.Environ()), []string{"/bin/sh", "-c", script}
	return list(ctx, spec, limits{maxListing, listingTime, time.AfterFunc, kill})
}

func list(ctx context.Context, spec Spec, limit limits) (Outcome, string) {
	file, err := outputFile()
	if err != nil {
		now := time.Now()
		return Outcome{Code: noResult, Output: fmt.Sprintf("cannot start %s: %s", Label(spec.Argv), err), Ended: NotStarted, Started: now, Finished: now}, ""
	}
	defer func() { _ = file.Close() }()
	spec.stdout = file
	outcome := run(ctx, spec, limit)
	text, err := io.ReadAll(io.NewSectionReader(file, 0, limit.capture+1))
	switch {
	case err != nil:
		outcome.Code, outcome.Ended = noResult, Failed
	case int64(len(text)) > limit.capture: // it ended before anybody looked at the size
		outcome.Code, outcome.Ended = -int(syscall.SIGKILL), KilledSize
	default:
		return outcome, decode(text)
	}
	return outcome, ""
}

// killLeft kills what a listing that has ended left running. ponytail: the listing is reaped already, so another process
// could have its id by now if nothing of its group is left; macOS gives ids out in order, so that practically never happens.
func killLeft(group int, spec Spec, limit limits) {
	if spec.stdout != nil {
		_ = limit.kill(group) // allow-no-ignored-error: mostly nothing is left
	}
}
