// A throwaway repository for the tests of the gate.
package testprotection

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

// The caller's git setup (a hook's GIT_* variables, a global hook or commit signing) must not reach the tests.
func TestMain(m *testing.M) {
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		_ = os.Setenv(name, value)
	}
	os.Exit(m.Run())
}

type repo struct {
	*testing.T
	root string
}

// newRepo commits the files as the base every test starts from.
func newRepo(t *testing.T, files map[string]string) repo {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := repo{t, root}
	r.git("init", "-q", "-b", "main")
	for path, content := range files {
		r.write(path, content)
	}
	r.commit()
	r.git("branch", "base")
	return r
}

func (r repo) git(args ...string) {
	r.Helper()
	if output, err := exec.Command("git", append([]string{"-C", r.root}, args...)...).CombinedOutput(); err != nil {
		r.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func (r repo) commit() {
	r.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "c")
}

func (r repo) write(path, content string) {
	r.Helper()
	file := filepath.Join(r.root, path)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		r.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		r.Fatal(err)
	}
}

func (r repo) remove(path string) {
	r.Helper()
	if err := os.Remove(filepath.Join(r.root, path)); err != nil {
		r.Fatal(err)
	}
}

// worktree looks at the files on disk, committed at the commits since the base.
func (r repo) worktree() Scan { return Scan{Root: r.root} }

func (r repo) committed() Scan {
	r.Helper()
	r.commit()
	return Scan{Root: r.root, Changes: gitfiles.Changes{Committed: true, Base: "base", Head: "HEAD"}}
}

func (r repo) scan(scan Scan) ([]Finding, []Item) {
	r.Helper()
	findings, items, err := scan.Run(r.Context())
	if err != nil {
		r.Fatal(err)
	}
	return findings, items
}

// wantRules checks the "path rule" of every finding, in any order.
func (r repo) wantRules(scan Scan, want ...string) []Item {
	r.Helper()
	findings, items := r.scan(scan)
	var got []string
	for _, found := range findings {
		got = append(got, found.Path+" "+found.Rule)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		r.Errorf("findings %q, want %q", got, want)
	}
	return items
}

func approve(items ...Item) []gate.File {
	var approved []gate.File
	for _, item := range items {
		approved = append(approved, gate.File{Path: item.Path, Fingerprint: item.Fingerprint})
	}
	return approved
}

func text(value string) *string { return &value }

// run is the command line: exit code, output and errors.
func (r repo) run(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := Main(r.Context(), append([]string{"--root", r.root}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (r repo) file(content any) string {
	r.Helper()
	raw, err := json.Marshal(content)
	if err != nil {
		r.Fatal(err)
	}
	path := filepath.Join(r.TempDir(), "input.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		r.Fatal(err)
	}
	return path
}
