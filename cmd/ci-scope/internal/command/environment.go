// The environment of a check's command.
package command

import (
	"slices"
	"strings"
)

// gitLocation is what git sets for a hook (`git rev-parse --local-env-vars`). Inherited by a check, these point every
// git call in it at the hook's repository instead of the check's own folder.
var gitLocation = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_DIR", "GIT_GRAFT_FILE", "GIT_IMPLICIT_WORK_TREE",
	"GIT_INDEX_FILE", "GIT_INTERNAL_SUPER_PREFIX", "GIT_NO_REPLACE_OBJECTS", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX",
	"GIT_REPLACE_REF_BASE", "GIT_SHALLOW_FILE", "GIT_WORK_TREE",
}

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
		return slices.Contains(gitLocation, name)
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
