// The GitHub Actions rule and the list of owner requests.
package run

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// workflows makes a project with files in .github/workflows; a name that ends in "/" is a folder.
func workflows(t *testing.T, names ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range names {
		path := filepath.Join(root, ".github/workflows", name)
		folder := filepath.Dir(path)
		if strings.HasSuffix(name, "/") {
			folder = path
		}
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if folder != path {
			if err := os.WriteFile(path, nil, 0); err != nil { // nobody may read it, and nobody has to
				t.Fatal(err)
			}
		}
	}
	return root
}

func wantLegacy(t *testing.T, root string, found ...string) {
	t.Helper()
	var want []result.Result
	if found != nil {
		detail := "remove .github/workflows/" + strings.Join(found, ", .github/workflows/") + " (GitHub Actions is not used: CI Scope is the only check)"
		want = []result.Result{{ID: "legacy-gates", Status: result.Failed, Detail: detail}}
	}
	if got, err := legacyGates(root); err != nil || !slices.Equal(got, want) {
		t.Errorf("%+v and error %v, want %+v", got, err, want)
	}
}

func TestEveryWorkflowFileFails(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"ci.yml", "x.yaml", "my ci.yml", ".hidden.yml", ".hidden.yaml", ".yml", "CI.YML", "ci.Yaml", "CI.YAML"} {
		wantLegacy(t, workflows(t, name), name)
	}
	wantLegacy(t, workflows(t, "d.yml", "b.yml", "a.yml", "c.yaml", "aa.yaml", "README.md"), "a.yml", "aa.yaml", "b.yml", "c.yaml", "d.yml")
	wantLegacy(t, workflows(t, "ci.yml/"), "ci.yml") // it can hide a file of the same name
	linked := workflows(t, "../../docs/ci.yml")
	for name, target := range map[string]string{".github/workflows": "../docs", "docs/broken.yml": "nowhere", "docs/folder.yaml": "."} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(linked, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(linked, name)); err != nil {
			t.Fatal(err)
		}
	}
	wantLegacy(t, linked, "broken.yml", "ci.yml", "folder.yaml")
}

func TestOtherFilesAreNoWorkflows(t *testing.T) {
	t.Parallel()
	wantLegacy(t, workflows(t))
	wantLegacy(t, workflows(t, "README.md", "ci.yml.disabled", "ci.yaml~", "notyml", "notyaml", "sub/x.yml", "../dependabot.yml", "../workflow/x.yml"))
	wantLegacy(t, workflows(t, "../workflows")) // a file
	wantLegacy(t, workflows(t, "../../.github"))
	closed := workflows(t, "ci.yml")
	if err := os.Chmod(filepath.Join(closed, ".github/workflows"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(closed, ".github/workflows"), 0o700) }) // for the end of the test
	if got, err := legacyGates(closed); err == nil {
		t.Errorf("a folder nobody can read has no workflows: %+v", got)
	}
}

func TestAWorkflowFailsTheRunBesideTheOtherChecks(t *testing.T) {
	w := newWorld(t)
	w.write(".github/workflows/ci.yml", "")
	code, stdout, _ := w.check("--tier", "commit", "--json", "--hook")
	want := append([]string{"protected-files", "legacy-gates"}, fast[1:]...)
	if got := ids(t, stdout); code != 1 || !slices.Equal(got, want) || !strings.HasPrefix(stdout, failed+"legacy-gates: remove .github/workflows/ci.yml (") {
		t.Errorf("exit %d, checks %q, %q", code, got, stdout)
	}
}

func TestRequestsPrintsTheOwnerRequestsAndRunsNoCheck(t *testing.T) {
	w := newWorld(t)
	reply := func(text string) {
		w.answers[statusRoute] = func(answer http.ResponseWriter) { _, _ = io.WriteString(answer, text) }
	}
	reply(`{"requests":[{"id":7,"status":"approved","kind":"protected","pullRequest":29,"headSha":"a0d92377ae66","paths":["modified Cargo.lock","added b"]},
		{"id":8,"status":"pending","kind":"tests","pullRequest":null,"headSha":"","paths":[]},
		{"id":9,"status":"rejected","kind":"tests","pullRequest":0,"headSha":"é234567890","paths":["x"]}]}`)
	const printed = "#7 approved protected PR #29 a0d92377: modified Cargo.lock, added b\n#8 pending tests no PR : \n#9 rejected tests no PR é2345678: x\n"
	w.gates = nil                                                                  // not needed for this
	w.want(0, printed, "", "--requests", "--event", "pull_request", "--base", "a") // nor is the head
	w.slowGit("")
	w.want(0, printed, "", "--requests", "--repository", "Org/Repo", "--head", "abc", "--start-on-stdin")
	if want := []string{statusRoute + "?repository=ForkHorizon/Example", statusRoute + "?repository=Org/Repo&head=abc"}; !slices.Equal(w.requests(), want) {
		t.Errorf("asked %q", w.requests())
	}
	if w.exists("python.log") || w.exists("git.log") {
		t.Error("a check ran, or git was asked for what the flags say")
	}
	reply(`{"requests":[]}`)
	w.want(0, "No owner requests for this repository.\n", "", "--requests")
	reply(`{"requests":[{"id":6,"status":"pending","kind":"tests","pullRequest":0,"headSha":"b","paths":["x"]},
		{"id":7,"status":"approved","kind":"protected","pullRequest":0,"headSha":"a"}]}`)
	w.want(2, "#6 pending tests no PR b: x\n"+failed+"'paths'\n", "", "--requests")
	w.answers[statusRoute] = refusing(401, "")
	w.want(0, "", "CI Scope: skipped locally — the server refused the request (401); the pull request check still applies\n", "--requests", "--hook")
	w.git("remote", "remove", "origin")
	w.want(2, failed+"cannot tell the GitHub repository from the origin remote\n", "", "--requests")
}
