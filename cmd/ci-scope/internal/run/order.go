// The order of the checks (owner, 2026-12-27): the fast ones, the language checks, the project's tests.
package run

import "github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/schedule"

// inOrder makes a check wait for the checks before it that it would disturb, or that would disturb it.
func inOrder(checks []schedule.Check) {
	for at := range checks {
		for _, other := range checks[:at] {
			if waits(checks[at], other) {
				checks[at].After = append(checks[at].After, other.Spec.ID)
			}
		}
	}
}

func waits(check, other schedule.Check) bool {
	switch {
	case !check.Spec.Full:
		return false
	case !other.Spec.Full: // a full check runs the project's code, which could change the limits and files a fast one reads
		return true
	case check.Spec.ID == "project-tests": // builds, installs and deletes what the language checks use
		return true
	}
	return builds(check) || builds(other)
}

// builds says whether a language check makes and deletes folders in the project: target, .build, node_modules. The others
// walk the whole project and fail when a folder is gone, and a build may need the packages or the folder of another.
func builds(check schedule.Check) bool {
	switch check.Spec.ID {
	case "rust-quality", "swift-quality", "swift-compile":
		return true
	case "web-quality":
		return installs(check)
	}
	return false
}

// installs says whether web-quality installs the packages: else tsc is its first command. A gate inside this process
// does not say, so it counts as one that does.
func installs(web schedule.Check) bool {
	return len(web.Commands) == 0 || web.Commands[0].Argv[0] != "node"
}
