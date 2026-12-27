// Fast checks, language checks, tests: each group at once, but for the checks that would disturb each other.
package run

import (
	"slices"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/schedule"
)

func TestChecksWaitForThoseThatWouldDisturbThem(t *testing.T) {
	t.Parallel()
	fast := []string{"code-linter", "test-protection"}
	npm, tsc := []string{"npm", "ci"}, []string{"node", "tsc"}
	for _, row := range []struct {
		web       []string            // its first command; nil is a gate inside this process
		languages []string            // in the order of the config
		more      map[string][]string // what they wait for besides the fast checks
	}{
		{tsc, []string{"go-quality", "python-quality", "web-quality"}, nil},
		{npm, []string{"go-quality", "python-quality", "web-quality"}, map[string][]string{"web-quality": {"go-quality", "python-quality"}}},
		{nil, []string{"go-quality", "web-quality"}, map[string][]string{"web-quality": {"go-quality"}}},
		{npm, []string{"web-quality", "go-quality", "python-quality"}, map[string][]string{
			"go-quality": {"web-quality"}, "python-quality": {"web-quality"},
		}},
		{tsc, []string{"web-quality", "rust-quality", "go-quality"}, map[string][]string{
			"rust-quality": {"web-quality"}, "go-quality": {"rust-quality"},
		}},
		{tsc, []string{"swift-quality", "swift-compile", "web-quality"}, map[string][]string{
			"swift-compile": {"swift-quality"}, "web-quality": {"swift-quality", "swift-compile"},
		}},
	} {
		var checks []schedule.Check
		for _, id := range slices.Concat(fast, row.languages, []string{"project-tests"}) {
			check := schedule.Check{Spec: checkspec.Spec{ID: id, Full: !slices.Contains(fast, id)}}
			if id == "web-quality" && row.web != nil {
				check.Commands = []checkspec.Command{{Argv: row.web}, {Argv: tsc}}
			}
			checks = append(checks, check)
		}
		inOrder(checks)
		for _, check := range checks {
			var want []string
			switch id := check.Spec.ID; {
			case id == "project-tests":
				want = slices.Concat(fast, row.languages)
			case check.Spec.Full:
				want = slices.Concat(fast, row.more[id])
			}
			if !slices.Equal(check.After, want) {
				t.Errorf("web %q, %q: %s waits for %q, want %q", row.web, row.languages, check.Spec.ID, check.After, want)
			}
		}
	}
}

// The language checks and the tests would win the race here: a check that they wait for takes its time, and fails.
func TestFastChecksThenLanguageChecksThenTheProjectsTests(t *testing.T) {
	w := newWorld(t)
	w.lanes(`echo tests >> "$W/order"`, true)
	w.config["lanes"].(map[string]any)["language"] = map[string]any{"enabled": true, "adapters": []any{"swift"}}
	w.gate("code-linter", `sleep 0.3; echo fast >> "$W/order"; exit 1`)
	w.gate("swift-quality-gate", `echo quality >> "$W/order"`)
	w.gate("swift-compile-gate", `sleep 0.3; echo compile >> "$W/order"; exit 1`)
	if code, stdout, _ := w.check(); code != 1 || w.log("order") != "fast\nquality\nquality\nquality\ncompile\ntests\n" {
		t.Errorf("exit %d, %q, order %q", code, stdout, w.log("order"))
	}
}

func TestSwiftCompileStartsAfterSwiftQuality(t *testing.T) {
	w := newWorld(t)
	w.lanes("", false)
	w.config["lanes"].(map[string]any)["language"] = map[string]any{"enabled": true, "adapters": []any{"swift"}}
	w.gate("swift-quality-gate", `sleep 0.3; echo quality >> "$W/order"; exit 1`)
	w.gate("swift-compile-gate", `echo compile >> "$W/order"`)
	if code, stdout, _ := w.check(); code != 1 || w.log("order") != "quality\ncompile\n" {
		t.Errorf("exit %d, %q, order %q", code, stdout, w.log("order"))
	}
}
