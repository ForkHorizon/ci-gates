// The checks a server config enables, in order, and their settings.
package checkspec

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
)

// Spec is one check to run.
type Spec struct {
	ID       string   // also names the check's commands
	Config   string   // the file with its settings, "" when it has none
	Ignore   []string // of duplicate-blocks: the owner's patterns of paths to leave out
	MinLines int      // of duplicate-blocks: the shortest copy that is reported
	Full     bool     // runs in the push tier only
	Steps    []Step   // of project-tests, at least one
}

// Step is one command of the project's tests.
type Step struct{ Name, Runner, Command string }

var languageChecks = map[string][]string{
	"swift":  {"swift-quality", "swift-compile"},
	"python": {"python-quality"},
	"go":     {"go-quality"},
	"web":    {"web-quality"},
	"rust":   {"rust-quality"},
}

var runners = []string{"cargo", "pytest", "unittest", "vitest", "node", "go", "swift", "xcodebuild", "gradle", "other"}

// Build returns the checks of a config from server.Run and writes the config file of code-linter to configDir. That folder must be
// outside the checkout: the project must not be able to edit the limits it is held to. A relative one is an error,
// because the commands run in the checkout and would find the project's own files there.
func Build(config map[string]any, configDir string) ([]Spec, error) {
	if !filepath.IsAbs(configDir) {
		return nil, fmt.Errorf("the folder for the config files must be absolute: %q", configDir)
	}
	if version, _ := config["schema"].(json.Number); version != "1" {
		return nil, errors.New("unsupported project config schema")
	}
	var r reader
	lanes := get[map[string]any](&r, config, "lanes")
	specs := codeRules(&r, get[map[string]any](&r, lanes, "code-rules"), configDir)
	if get[bool](&r, get[map[string]any](&r, lanes, "agent-guard"), "enabled") {
		specs = append(specs, Spec{ID: testProtection}, Spec{ID: "agent-docs-stable"})
	}
	if language := get[map[string]any](&r, lanes, "language"); get[bool](&r, language, "enabled") {
		for _, adapter := range texts(&r, language, "adapters") {
			checks, known := languageChecks[adapter]
			if !known {
				r.fail(fmt.Errorf("no check is available for language adapter: %s", adapter))
			}
			for _, id := range checks {
				specs = append(specs, Spec{ID: id, Full: true})
			}
		}
	}
	if tests := get[map[string]any](&r, lanes, "tests"); get[bool](&r, tests, "enabled") {
		specs = append(specs, Spec{ID: "project-tests", Full: true, Steps: steps(&r, tests)})
	}
	if r.err != nil {
		return nil, r.err
	}
	return specs, nil
}

func codeRules(r *reader, rules map[string]any, configDir string) []Spec {
	if !get[bool](r, rules, "enabled") {
		return nil
	}
	params := get[map[string]any](r, rules, "params")
	limits := linterConfig{
		MaxFileLines:      get[json.Number](r, params, "maxFileLines"),
		MaxFunctionLines:  get[json.Number](r, params, "maxFunctionLines"),
		MaxNestingDepth:   get[json.Number](r, params, "maxNestingDepth"),
		MaxParameters:     get[json.Number](r, params, "maxParameters"),
		MaxCommentLines:   5,
		MaxTypesPerFile:   5,
		IncludeExtensions: linterExtensions,
	}
	ignored := texts(r, params, "ignore")
	limits.Ignore = slices.Concat(linterIgnore, ignored)
	forbid := get[bool](r, params, "forbidSuppressions")

	linter := filepath.Join(configDir, "code-linter.json")
	r.write(linter, limits.text)
	specs := []Spec{{ID: "code-linter", Config: linter}}
	if forbid {
		specs = append(specs, Spec{ID: "forbidden-constructs"})
	}
	return append(specs, Spec{ID: "duplicate-blocks", Ignore: ignored, MinLines: 10}, Spec{ID: "file-roles"})
}

// steps are the typed steps of the tests lane; a bare command is one step named "tests".
func steps(r *reader, tests map[string]any) []Step {
	command := get[string](r, tests, "command")
	listed, _ := tests["steps"].([]any)
	if len(listed) == 0 {
		return []Step{{"tests", "other", command}}
	}
	found := make([]Step, 0, len(listed))
	for _, item := range listed {
		fields, _ := item.(map[string]any)
		runner, _ := fields["runner"].(string)
		if !slices.Contains(runners, runner) {
			runner = "other"
		}
		found = append(found, Step{get[string](r, fields, "name"), runner, get[string](r, fields, "command")})
	}
	return found
}
