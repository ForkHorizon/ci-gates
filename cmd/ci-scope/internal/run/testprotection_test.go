// Whole runs with the real gate of the existing tests.
package run

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/protectedfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/testprotection"
)

const (
	requestRoute = "/api/ci/v2/changes/test-request"
	reasonName   = "CI_SCOPE_TEST_EDIT_REASON"

	testFile  = "tests/ключ é.py"
	findings  = failed + "test-protection: tests/ключ%20é.py test-modified: existing test file has removed or changed lines"
	testsPass = "CI Scope: PASSED — 3 of 3 checks passed\n"
)

// owned is a world whose server also takes requests to the owner.
type owned struct {
	*world
	bodies []string
}

// newOwned has a project with one changed test and only the real test-protection.
func newOwned(t *testing.T, reason string) *owned {
	t.Setenv("HOME", t.TempDir()) // the settings also read the device file, which is the owner's
	o := &owned{world: newWorld(t)}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == requestRoute { // the world forgets the body
			body, err := io.ReadAll(request.Body)
			if err != nil {
				t.Error(err)
			}
			o.mu.Lock()
			o.bodies = append(o.bodies, string(body))
			o.mu.Unlock()
		}
		o.ServeHTTP(w, request)
	}))
	t.Cleanup(api.Close)
	t.Setenv("CI_SCOPE_URL", strings.Replace(api.URL, "127.0.0.1", "localhost", 1))
	t.Setenv("XDG_CONFIG_HOME", os.DevNull) // the developer's git/ignore could hide the file
	t.Setenv(reasonName, reason)
	o.gates[1] = testprotection.Gate{}
	o.lanes("", false)
	o.config["lanes"].(map[string]any)["agent-guard"] = map[string]any{"enabled": true}
	o.write(testFile, "a\nb\n")
	o.write("Makefile", "a:\n")
	o.git("add", "-A")
	o.git("commit", "-qm", "tests")
	o.write(testFile, "a\n")
	o.answers[baselineRoute] = refusing(200, `{"baseline":{"files":[]},"approved":[]}`)
	o.answers[requestRoute] = refusing(200, `{"id":41}`)
	return o
}

func (o *owned) posted() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.bodies)
}

// approves makes a route answer that the owner approved this content of a file.
func (o *owned) approves(route, shape, path, content string) {
	approved, err := json.Marshal([]map[string]string{{"path": path, "fingerprint": protectedfiles.Fingerprint(path, content)}})
	if err != nil {
		o.t.Fatal(err)
	}
	o.answers[route] = refusing(200, fmt.Sprintf(shape, approved))
}

func TestAnEditedTestFailsTheRunUntilTheOwnerApprovesIt(t *testing.T) {
	o := newOwned(t, "")
	o.want(1, findings+" | to ask the owner set "+reasonName+"='why the tests change'\n", "", "--tier", "commit", "--hook")
	o.approves(approvedRoute, `{"approved":%s}`, testFile, "a\nb\n") // the old content
	o.want(1, findings+" | to ask the owner set "+reasonName+"='why the tests change'\n", "", "--tier", "commit")
	o.approves(approvedRoute, `{"approved":%s}`, testFile, "a\n")
	o.want(0, testsPass, "", "--tier", "commit")
	if sent := o.posted(); len(sent) != 0 {
		t.Errorf("sent %q", sent)
	}
	if strings.Contains(o.sent.text.String(), "ci-scope gate") {
		t.Errorf("the gate ran as a command:\n%s", o.sent.text.String())
	}
}

func TestAReasonOpensOneRequestAndTheRunSaysWhatIsNext(t *testing.T) {
	o := newOwned(t, " why «é»\n")
	o.want(1, findings+" | request #41: owner approves in the Inbox, then commit again\n", "", "--tier", "commit", "--hook")
	const path = `tests/\u043a\u043b\u044e\u0447 \u00e9.py`
	want := `{"repository": "ForkHorizon/Example", "items": [{"path": "` + path + `", "kind": "modified", "fingerprint": "` +
		protectedfiles.Fingerprint(testFile, "a\n") + `", "previous": "` + protectedfiles.Fingerprint(testFile, "a\nb\n") +
		`"}], "reason": "why \u00ab\u00e9\u00bb"}`
	if sent := o.posted(); len(sent) != 1 || sent[0] != want {
		t.Errorf("sent %q\nwant %s", sent, want)
	}
	o.answers[requestRoute] = refusing(503, "")
	o.want(1, findings+" | could not ask the owner: the server refused the request (503)\n", "", "--tier", "commit")
}

func TestAPullRequestNeverAsksTheOwner(t *testing.T) {
	o := newOwned(t, "why")
	o.git("commit", "-qam", "edit")
	args := []string{"--tier", "commit", "--event", "pull_request", "--base", "HEAD~1", "--head", "HEAD"}
	o.want(1, findings+"\n", "", args...)
	if sent := o.posted(); len(sent) != 0 || slices.Contains(o.requests(), requestRoute) {
		t.Errorf("sent %q", sent)
	}
	o.approves(approvedRoute, `{"approved":%s}`, testFile, "a\n")
	o.want(0, testsPass, "", args...)
}

func TestARunnerConfigStopsThePullRequestAndNoCommit(t *testing.T) {
	o := newOwned(t, "why")
	o.git("checkout", "-q", ".")
	o.write("Makefile", "b:\n")
	const runner = failed + "test-protection: Makefile runner-config-changed: test runner configuration changed | Protected files need "
	for code, args := range [][]string{{"--hook"}, nil} {
		got, stdout, _ := o.check(append(args, "--tier", "commit", "--json")...)
		if got != code || !strings.HasPrefix(stdout, runner) || !strings.Contains(stdout, `changed", "deferred": true}`) {
			t.Errorf("%q: exit %d, %s", args, got, stdout)
		}
	}
	o.approves(baselineRoute, `{"baseline":{"files":[]},"approved":%s}`, "Makefile", "b:\n")
	o.want(0, testsPass, "", "--tier", "commit")
	if sent := o.posted(); len(sent) != 0 {
		t.Errorf("sent %q", sent)
	}
}
