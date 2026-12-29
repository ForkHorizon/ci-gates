// A small prepared folder for the tests: a clone, its history, a fixture and two run paths that are shell scripts.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain lets the test program stand in for the tool: the stubs and the reproduce commands start it.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "stub" || os.Args[1] == "hook" || os.Args[1] == "run") {
		main()
	}
	os.Exit(m.Run())
}

type world struct {
	t      *testing.T
	folder string
	pulls  []string // lines of the history
}

// pathScript is a run path: it starts two tools, tells the agent, asks the owner and prints a result.
const pathScript = `
cargo test --workspace >"$TMPDIR/ci-scope-output-$$" || exit 9
ruff check .
if [ "$CI_SCOPE_ACTIVITY" = 1 ]; then
  echo '@@activity {"plan":["alpha","beta"]}' >&2
  echo '@@activity {"check":"alpha","state":"passed"}' >&2
fi
if [ -n "$CI_SCOPE_TEST_EDIT_REASON" ]; then
  /usr/bin/curl -s -o /dev/null -H "x-ci-scope-config-token: $CI_SCOPE_CONFIG_TOKEN" -d '{"a": 1, "b": 2}' "$CI_SCOPE_URL/api/ci/v2/changes/test-request" || exit 9
fi
echo "CI Scope: PASSED"
echo '{"results": [{"id": "alpha", "status": "passed", "detail": "3 tests passed"}, {"id": "beta", "status": "passed", "detail": ""}], "configVersion": 7}'
`

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, folder: t.TempDir()}
	for _, name := range []string{"history", "clones/demo", "fixtures/demo", "old/scripts"} {
		if err := os.MkdirAll(w.path(name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.git("init", "-q", "-b", "main")
	w.git("remote", "add", "origin", "https://git.example/acme/demo.git")
	w.commit("a.txt", "one\n")
	w.git("update-ref", "refs/remotes/origin/main", "HEAD")
	w.git("checkout", "-q", "--detach")
	w.pull(1, w.commit("tests/a_test.txt", "first\n"))
	w.fixture(`{"version": 7, "protectedFiles": []}`, `{"files": []}`)
	w.sides(pathScript, pathScript)
	return w
}

func (w *world) path(name string) string { return filepath.Join(w.folder, name) }

func (w *world) write(name, text string, mode os.FileMode) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(w.path(name)), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.path(name), []byte(text), mode); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) sides(old, new string) {
	w.t.Helper()
	w.write("old/"+oldProgram, old, 0o600)
	w.write("new", "#!/bin/sh\n"+new, 0o700)
}

func (w *world) fixture(config, baseline string) {
	w.t.Helper()
	w.write("fixtures/demo/config.json", `{"config": `+config+`, "digest": "old"}`, 0o600)
	w.write("fixtures/demo/baseline.json", `{"baseline": `+baseline+`, "approved": []}`, 0o600)
	w.write("fixtures/demo/test-approved.json", `{"approved": []}`, 0o600)
}

func (w *world) git(args ...string) string {
	w.t.Helper()
	command := exec.Command("git", append([]string{"-C", w.path("clones/demo"), "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
	command.Env = append([]string{"PATH=" + os.Getenv("PATH")}, neutral...)
	output, err := command.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %s: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func (w *world) commit(name, text string) string {
	w.t.Helper()
	w.write("clones/demo/"+name, text, 0o644)
	w.git("add", "-A")
	w.git("commit", "-q", "-m", name)
	return w.git("rev-parse", "HEAD")
}

// pull adds a pull request to main to the history, oldest commit first.
func (w *world) pull(number int, commits ...string) {
	w.t.Helper()
	nodes := make([]string, 0, len(commits))
	for _, one := range commits {
		nodes = append(nodes, `{"commit": {"oid": "`+one+`"}}`)
	}
	w.pulls = append(w.pulls, fmt.Sprintf(`{"number": %d, "title": "x", "baseRefName": "main", "commits": {"nodes": [%s]}}`, number, strings.Join(nodes, ", ")))
	w.write("history/demo.jsonl", strings.Join(w.pulls, "\n")+"\n", 0o600)
}

// run runs the tool and gives its exit code, summary and unexplained differences.
func (w *world) run(more ...string) (code int, summary string, found []record) {
	w.t.Helper()
	code, stderr := w.start(w.t.Context(), more...)
	if code == 2 {
		w.t.Fatalf("no comparison: %s", stderr)
	}
	return code, w.read("out/summary.md"), w.records("out/differences.jsonl")
}

func (w *world) start(ctx context.Context, more ...string) (int, string) {
	var stdout, stderr bytes.Buffer
	code := command(ctx, append(w.args(), more...), &stdout, &stderr)
	return code, stderr.String()
}

func (w *world) args() []string {
	return []string{
		"run", "--old-gates", w.path("old"), "--new-bin", w.path("new"), "--history", w.path("history"),
		"--clones", w.path("clones"), "--fixtures", w.path("fixtures"), "--out", w.path("out"), "--python", "/bin/sh",
	}
}

func (w *world) read(name string) string {
	w.t.Helper()
	raw, err := os.ReadFile(w.path(name))
	if err != nil {
		w.t.Fatal(err)
	}
	return string(raw)
}

func (w *world) records(name string) []record {
	w.t.Helper()
	var found []record
	lines := bufio.NewScanner(strings.NewReader(w.read(name)))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var one record
		if err := json.Unmarshal(lines.Bytes(), &one); err != nil {
			w.t.Fatal(err)
		}
		found = append(found, one)
	}
	return found
}

// state is every file of the clone with its content: a run must change none. Their times are not in it, as git may set the
// time of an object file whose content a side writes again.
func (w *world) state() string {
	w.t.Helper()
	var state strings.Builder
	err := filepath.WalkDir(w.path("clones/demo"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			_, _ = fmt.Fprintln(&state, path)
			return err
		}
		raw, err := os.ReadFile(path)
		_, _ = fmt.Fprintf(&state, "%s %x\n", path, sha256.Sum256(raw))
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return state.String()
}
