// Patterns, unreadable files and the copies of Python's test data.
package protectedfiles

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
)

type match struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path"`
	Matches bool   `json:"matches"`
}

func TestPatternsMatchTheSamePathsAsInPython(t *testing.T) {
	t.Parallel()
	var rows []match
	readJSON(t, "matches.json", &rows)
	if len(rows) < 108 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, row := range rows {
		if got := compile(row.Pattern).MatchString(row.Path); got != row.Matches {
			t.Errorf("%q matches %q: %v", row.Pattern, row.Path, got)
		}
	}
}

// TestTheCopiesOfPythonsTestDataAreEqual goes with the Python module (task 269). The vectors shared with the server come
// first in fingerprints.json; the rows of matches.json are asked again.
func TestTheCopiesOfPythonsTestDataAreEqual(t *testing.T) {
	t.Parallel()
	const script = `
import json, sys
from scripts.ci_policy.protected_files import matches_pattern
from tests.policy.test_fingerprint_parity import TYPESCRIPT_VECTORS
from tests.policy.test_lock_files import LOCK_VECTORS
rows = json.load(sys.stdin)
for row in rows:
    row["matches"] = matches_pattern(row["pattern"], row["path"])
vectors = [dict(zip(("path", "content", "fingerprint"), row)) for row in TYPESCRIPT_VECTORS + LOCK_VECTORS]
print(json.dumps({"vectors": vectors, "matches": rows}))`
	file, err := os.Open("testdata/matches.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	command := exec.CommandContext(t.Context(), "python3", "-B", "-c", script)
	command.Dir, command.Stdin, command.Stderr = "../../../../..", file, os.Stderr
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	type vector struct{ Path, Content, Fingerprint string }
	var python struct {
		Vectors []vector
		Matches []match
	}
	if err := json.Unmarshal(output, &python); err != nil || len(python.Vectors) < 26 {
		t.Fatalf("%d vectors, %v", len(python.Vectors), err)
	}
	var vectors []vector
	var matches []match
	readJSON(t, "fingerprints.json", &vectors)
	readJSON(t, "matches.json", &matches)
	if !slices.Equal(vectors[:min(len(python.Vectors), len(vectors))], python.Vectors) {
		t.Error("the vectors of tests/policy are not those of fingerprints.json")
	}
	if !slices.Equal(matches, python.Matches) {
		t.Error("matches_pattern does not give the rows of matches.json")
	}
}

func TestSettingsThatMeanTheSameHaveOneFingerprint(t *testing.T) {
	t.Parallel()
	const tests = `{"scripts": {"test": "node --test"}}`
	for _, row := range []struct {
		name, one, other string
		same             bool
	}{
		{"Cargo.toml", "[workspace]\nlints.rust.unsafe_code = \"forbid\"\n", "[workspace]\nlints.rust.unsafe_code = \"allow\"\n", false},
		{"Cargo.toml", "[workspace]\nlints.rust.unsafe_code = \"forbid\"\n", "[workspace.lints.rust]\nunsafe_code = \"forbid\"\n", true},
		{"package.json", tests, `{"scripts": {"test": "node --test", "verify": "echo ok"}}`, false},
		{"package.json", tests, `{"scripts": {"test": "node --test", "postinstall": "x"}}`, false},
		{"package.json", tests, `{"version": "2", "scripts": {"test": "node --test"}, "dependencies": {"a": "1"}}`, true},
		{"package.json", `{"scripts": {"test": "\udc00"}}`, `{"scripts": {"test": "\udc01"}}`, false},
	} {
		if same := Fingerprint(row.name, row.one) == Fingerprint(row.name, row.other); same != row.same {
			t.Errorf("%s and %s are the same: %v", row.one, row.other, same)
		}
	}
}

// A failed result would let a commit through, so a run must not get one.
func TestAFileOrPatternThatCannotBeReadIsNoResult(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deny.toml"), nil, 0); err != nil {
		t.Fatal(err)
	}
	for want, patterns := range map[string]any{
		"permission denied":  []any{"deny.toml"},
		"is float64":         []any{1.0},
		"is string, not []i": "deny.toml",
	} {
		func() {
			defer func() {
				failure, _ := recover().(error)
				if failure == nil || !strings.Contains(failure.Error(), want) {
					t.Errorf("%v: %v", patterns, failure)
				}
			}()
			in := gate.Input{Root: root, Files: []string{"deny.toml"}, Config: map[string]any{"protectedFiles": patterns}}
			t.Errorf("%v: %+v", patterns, Gate{}.Run(t.Context(), in))
		}()
	}
}
