// What the edit-time guard blocks, and that it never blocks when it cannot look.
package testprotection

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func (r repo) guard(file any) int {
	r.Helper()
	payload, err := json.Marshal(map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": file}})
	if err != nil {
		r.Fatal(err)
	}
	var stderr bytes.Buffer
	code := GuardMain(r.Context(), []string{r.root}, bytes.NewReader(payload), &stderr)
	if (code == guardBlocks) != strings.HasPrefix(stderr.String(), "Existing test files are protected: ") {
		r.Errorf("%v: exit %d: %q", file, code, stderr.String())
	}
	return code
}

func TestTheGuardRefusesOnlyEditsOfTrackedTests(t *testing.T) {
	r := pythonRepo(t)
	t.Setenv(guardOverride, "")
	for file, want := range map[string]int{
		filepath.Join(r.root, "tests/test_a.py"):   guardBlocks,
		"tests/test_a.py":                          guardBlocks,
		"tests/../tests/test_a.py":                 guardBlocks,
		filepath.Join(r.root, "tests/test_new.py"): 0,
		filepath.Join(r.root, "app.py"):            0,
		"/etc/hosts":                               0,
		"":                                         0,
	} {
		if got := r.guard(file); got != want {
			t.Errorf("%s: exit %d", file, got)
		}
	}
	r.remove("tests/test_a.py")
	if r.guard("tests/test_a.py") != guardBlocks {
		t.Error("a tracked test that is gone from disk may be written")
	}
}

func TestTheGuardNeverBlocksOnWhatItCannotRead(t *testing.T) {
	r := pythonRepo(t)
	t.Setenv(guardOverride, "")
	if r.guard(nil) != 0 || r.guard(7) != 0 {
		t.Error("a payload without a path blocks")
	}
	var stderr bytes.Buffer
	payload := `{"tool_input": {"file_path": "tests/test_a.py"}}`
	if GuardMain(t.Context(), []string{r.root}, strings.NewReader("not json"), &stderr) != 0 ||
		GuardMain(t.Context(), []string{t.TempDir()}, strings.NewReader(payload), &stderr) != 0 ||
		GuardMain(t.Context(), nil, strings.NewReader(payload), &stderr) != 0 {
		t.Error("it blocks")
	}
	r.write(".test-protection.json", "{")
	if r.guard("tests/test_a.py") != 0 {
		t.Error("a broken config blocks")
	}
}

func TestTheGuardReadsTheProjectsPatternsAndTheOverride(t *testing.T) {
	r := newRepo(t, map[string]string{".test-protection.json": `{"patterns": ["^specs/"]}`, "specs/a.rb": "x\n"})
	t.Setenv(guardOverride, "")
	if r.guard("specs/a.rb") != guardBlocks {
		t.Error("a pattern of the project is ignored")
	}
	t.Setenv(guardOverride, "1")
	if r.guard("specs/a.rb") != 0 {
		t.Error("the override is ignored")
	}
}
