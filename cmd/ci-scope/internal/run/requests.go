// `ci-scope check --requests`: what happened to the owner requests of a repository.
package run

import (
	"context"
	"fmt"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/server"
)

// ownerRequests has one line per request, also for those before one that cannot be read: no browser, app or Touch ID is needed to see whether the owner has decided.
func ownerRequests(ctx context.Context, client *server.Client, opts Options) (string, error) {
	repository, err := repositoryOf(ctx, opts)
	if err != nil {
		return "", err
	}
	found, err := client.RequestStatus(ctx, repository, opts.Head)
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		return "No owner requests for this repository.\n", nil
	}
	var text strings.Builder
	for _, request := range found {
		for _, name := range []string{"pullRequest", "id", "status", "kind", "headSha", "paths"} {
			if _, sent := request[name]; !sent {
				return text.String(), fmt.Errorf("'%s'", name)
			}
		}
		pull := "no PR"
		if number := fmt.Sprint(request["pullRequest"]); request["pullRequest"] != nil && number != "0" {
			pull = "PR #" + number
		}
		listed, _ := request["paths"].([]any)
		paths := make([]string, 0, len(listed))
		for _, path := range listed {
			paths = append(paths, fmt.Sprint(path))
		}
		_, _ = fmt.Fprintf(&text, "#%v %v %v %s %s: %s\n", request["id"], request["status"], request["kind"], pull,
			result.Head(fmt.Sprint(request["headSha"]), 8), strings.Join(paths, ", "))
	}
	return text.String(), nil
}
