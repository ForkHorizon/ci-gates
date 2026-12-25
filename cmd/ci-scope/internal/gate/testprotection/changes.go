// The files a change touches, as git lists them.
package testprotection

import (
	"context"
	"fmt"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

const linkMode = "120000"

// change is a path git reports as changed; old and new differ for a rename. link: it is or was a symbolic link.
type change struct {
	status, old, new string
	link             bool
}

func (s Scan) changedFiles(ctx context.Context) ([]change, error) {
	output, err := gitfiles.Git(ctx, s.Root, "diff", "--raw", "-M", "-z", "--ignore-submodules=none", s.Changes.Revision(), "--")
	if err != nil {
		return nil, err
	}
	var changed []change
	for tokens := strings.Split(output, "\x00"); len(tokens) > 1 && tokens[0] != ""; {
		fields := strings.Fields(tokens[0]) // ":100644 120000 <id> <id> R100"
		if len(fields) != 5 {
			return nil, fmt.Errorf("git diff --raw gave %q", tokens[0])
		}
		file := change{status: fields[4][:1], old: tokens[1], new: tokens[1]}
		file.link = fields[0] == ":"+linkMode || fields[1] == linkMode
		tokens = tokens[2:]
		switch file.status {
		case "R", "C":
			file.new, tokens = tokens[0], tokens[1:]
		case "T": // a file became a link, or the other way round
			file.status = "M"
		}
		changed = append(changed, file)
	}
	return changed, nil
}
