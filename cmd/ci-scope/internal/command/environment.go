// The environment of a check's command.
package command

import (
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

// Disposable is the variable, set to 1, with which a caller says that nobody works in the checkout: this program may then
// delete everything in it that is not of the commit. It is said of that one checkout, so the commands, which may check
// another one, do not see it.
const Disposable = "CI_SCOPE_DISPOSABLE_CHECKOUT"

// environment is base and the spec's extra variables without git's hook variables. While somebody listens, cargo is
// asked for its build bar and pytest for "test n of total". The last value of a name counts.
func environment(spec Spec, base []string) []string {
	if spec.Env != nil {
		return spec.Env
	}
	value := map[string]string{}
	env := slices.DeleteFunc(slices.Concat(base, spec.Extra), func(entry string) bool {
		name, text, _ := strings.Cut(entry, "=")
		value[name] = text
		return name == Disposable || gitfiles.FromHook(name)
	})
	if spec.Activity == nil {
		return env
	}
	for _, bar := range [][2]string{{"CARGO_TERM_PROGRESS_WHEN", "always"}, {"CARGO_TERM_PROGRESS_WIDTH", "200"}} {
		if _, set := value[bar[0]]; !set {
			env = append(env, bar[0]+"="+bar[1])
		}
	}
	// Without the folder pytest would stop at a plugin it cannot find.
	if spec.Scripts != "" && slices.ContainsFunc(spec.Argv, func(word string) bool { return strings.Contains(word, "pytest") }) {
		path := spec.Scripts
		if old := value["PYTHONPATH"]; old != "" {
			path += ":" + old
		}
		env = append(env, "CI_SCOPE_PYTEST_PROGRESS=1", "PYTHONPATH="+path,
			"PYTEST_ADDOPTS="+strings.TrimSpace(value["PYTEST_ADDOPTS"]+" -p ci_scope_pytest_progress"))
	}
	return env
}
