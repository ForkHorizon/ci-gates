// Questions git may refuse to answer.
package gitfiles

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Ask is git's answer to a question that may have none: "" when git refuses it. An error means that git did not run or was killed.
func Ask(ctx context.Context, root string, args ...string) (string, error) {
	output, err := inherited(ctx, root, args...)
	var said refusal
	var silent silentError
	if errors.As(err, &said) || errors.As(err, &silent) && silent.Exited() {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("cannot run git: %w", err)
	}
	return strings.TrimSuffix(output, "\n"), nil
}

// refusal is what git wrote about its failure.
type refusal string

func (r refusal) Error() string { return string(r) }
