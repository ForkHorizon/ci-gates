// A whole run with the gates ported from Python (task 270).
package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
)

func TestThePortedGatesStartNoPython(t *testing.T) {
	w := newWorld(t)
	w.gates = append(gate.Registry{passing("protected-files"), passing("test-protection")}, gates...)
	w.config["lanes"].(map[string]any)["agent-guard"] = map[string]any{"enabled": true}
	block := "\"\"\"Counts.\"\"\"\n"
	for _, line := range strings.Split("abcdefghijkl", "") {
		block += line + " = " + line + "(1)\n"
	}
	w.write("one.py", block)
	w.want(0, "CI Scope: PASSED — 7 of 7 checks passed\n", "", "--tier", "commit")
	for _, script := range []string{"forbidden", "duplicate", "file_roles", "agent_docs"} {
		if strings.Contains(w.log("python.log"), script) {
			t.Errorf("Python ran %s:\n%s", script, w.log("python.log"))
		}
	}
	w.write("two.py", block)
	w.write("x.ts", "let a: any\n")
	w.write("AGENTS.md", "Since 2026-01-01\n")
	code, stdout, stderr := w.check("--tier", "commit", "--json")
	for _, want := range []string{
		"one.py:1 duplicates: two.py:1-13", "x.ts:1 no-any", "x.ts:1 missing-file-header", "AGENTS.md:1 no-date",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("no %q in %s", want, stdout)
		}
	}
	if code != 1 || stderr != "" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	w.config["lanes"].(map[string]any)["code-rules"].(map[string]any)["params"].(map[string]any)["ignore"] = []any{"two.py"}
	if _, stdout, _ = w.check("--tier", "commit"); strings.Contains(stdout, "duplicate-blocks") {
		t.Errorf("the owner's ignored path is reported: %s", stdout)
	}
}

// TestAPullRequestComparesItsCommits: the checkout is clean, so against HEAD nothing would be new.
func TestAPullRequestComparesItsCommits(t *testing.T) {
	w := newWorld(t)
	w.gates = append(gate.Registry{passing("protected-files"), passing("test-protection")}, gates...)
	w.write("x.ts", "let a: any\n")
	w.git("add", ".")
	w.git("commit", "-qm", "second")
	code, stdout, _ := w.check("--tier", "commit", "--event", "pull_request", "--base", "HEAD~1", "--head", "HEAD")
	if code != 1 || !strings.Contains(stdout, "x.ts:1 no-any") || !strings.Contains(stdout, "x.ts:1 missing-file-header") {
		t.Errorf("exit %d, %s", code, stdout)
	}
	w.want(0, "CI Scope: PASSED — 5 of 5 checks passed\n", "", "--tier", "commit")
}

func TestARepositoryWithoutFilesPasses(t *testing.T) {
	w := newWorld(t)
	w.gates = append(gate.Registry{passing("protected-files"), passing("test-protection")}, gates...)
	w.git("rm", "-q", "a b.txt")
	w.want(0, "CI Scope: PASSED — 5 of 5 checks passed\n", "", "--tier", "commit")
}

func TestTheConfigFolderIsOutsideOfTheProjectAndRemoved(t *testing.T) {
	w := newWorld(t)
	w.gate("code-linter", `while [ "$1" != --config ]; do shift; done; [ -f "$2" ] && echo "$2" > "$W/place"`)
	w.want(0, "CI Scope: PASSED — 5 of 5 checks passed\n", "", "--tier", "commit")
	place := strings.TrimSpace(w.log("place"))
	if place == "" || strings.HasPrefix(place, w.root) {
		t.Fatalf("the config is at %q", place)
	}
	if _, err := os.Stat(filepath.Dir(place)); err == nil {
		t.Errorf("the folder of %s is still there", place)
	}
}
