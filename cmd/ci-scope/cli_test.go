// Tests flag parsing and the next: line of the ci-scope command.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/action"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/wait"
)

func TestTextErrorsEndWithNextLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer ts.Close()
	t.Setenv("CI_SCOPE_URL", strings.Replace(ts.URL, "127.0.0.1", "localhost", 1))
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "test-read-token")
	var out, errOut bytes.Buffer
	code := runCommand([]string{"status", "--repository", "owner/repo", "--head", testHead}, &out, &errOut)
	if code != 2 || !strings.Contains(out.String(), "\nnext: the CI Scope server did not answer; wait a minute") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
	t.Setenv("CI_SCOPE_URL", "")
	out.Reset()
	if code := runCommand([]string{"rerun", "--repository", "owner/repo", "--head", testHead}, &out, &errOut); code != 2 || !strings.Contains(out.String(), "\nnext: fix the error above") {
		t.Fatalf("setup error exit=%d output=%q", code, out.String())
	}
}

func TestUniqueFlagPrefixesAreAccepted(t *testing.T) {
	got, err := parseOptions([]string{"status", "--repo", "owner/repo", "--js", "--hea=" + testHead}, &bytes.Buffer{})
	if err != nil || got.Repository != "owner/repo" || !got.JSON || got.Head != testHead {
		t.Fatalf("options=%+v err=%v", got, err)
	}
	if _, err := parseOptions([]string{"doctor", "--re", "x"}, &bytes.Buffer{}); err == nil {
		t.Fatal("ambiguous prefix --re accepted")
	}
	if !hasJSONFlag([]string{"--js"}) || hasJSONFlag([]string{"--json=false"}) {
		t.Fatal("JSON flag detection")
	}
}

func TestRound12HelpTimeoutAndQuickCancel(t *testing.T) {
	for _, arg := range []string{"-h", "--he"} {
		if _, err := parseOptions([]string{"wait", arg}, &bytes.Buffer{}); err == nil || strings.Contains(err.Error(), "head") {
			t.Fatalf("%s: err=%v", arg, err)
		}
	}
	if v := wait.TimeoutVerdict(core.Verdict{}); v.State != "ERROR" || v.Code != 0 || core.ExitCodes[v.State] != 2 || v.Reason != "server" {
		t.Fatalf("no server answer reported as %#v", v)
	}
	job := map[string]any{"id": "job", "status": "cancelled", "report": map[string]any{"status": "cancelled"}}
	if got, ambiguous := action.CanceledCandidate([]map[string]any{job}, nil, 1, 1); ambiguous || got == nil || !action.CancelledWhileRunning(got) {
		t.Fatalf("quick running cancel: got=%v ambiguous=%v", got, ambiguous)
	}
}

func TestRootThatIsNotACheckoutNeverUsesTheCurrentRepository(t *testing.T) {
	cwd := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/cwdowner/cwdrepo.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", cwd}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Chdir(cwd)
	got, err := core.ResolveTarget(core.Options{Root: t.TempDir(), Head: testHead})
	if err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("target=%+v err=%v", got, err)
	}
}

func TestStatusRefusalTellsTheOwner(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":"forbidden_thing"}`))
	}))
	defer ts.Close()
	t.Setenv("CI_SCOPE_URL", strings.Replace(ts.URL, "127.0.0.1", "localhost", 1))
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "test-read-token")
	var out, errOut bytes.Buffer
	code := runCommand([]string{"status", "--repository", "owner/repo", "--head", testHead}, &out, &errOut)
	if code != 2 || !strings.Contains(out.String(), "refused the request (403, forbidden_thing): tell the owner") || strings.Contains(out.String(), "request rejected") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestUsageErrorsFollowTheContractOnStdout(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{{}, {"frob"}, {"status", "--bogus"}} {
		var out, errOut bytes.Buffer
		code := runCommand(args, &out, &errOut)
		if code != 2 || !strings.HasPrefix(out.String(), "CI Scope: ERROR — ") || !strings.Contains(out.String(), "\nnext: ") {
			t.Fatalf("%v: exit=%d stdout=%q", args, code, out.String())
		}
	}
}

func TestRefusedOwnerRequestReadIsNotAWait(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/changes/status") {
			w.WriteHeader(403)
			return
		}
		_, _ = fmt.Fprintf(w, `{"recent":[{"id":"job","repository":"owner/repo","headSha":%q,"pullRequest":12,"status":"failed","updatedAt":1,"report":{"status":"failed","checks":[{"id":"unit","status":"failed"}]}}]}`, testHead)
	}))
	defer ts.Close()
	t.Setenv("CI_SCOPE_URL", strings.Replace(ts.URL, "127.0.0.1", "localhost", 1))
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "test-read-token")
	var out, errOut bytes.Buffer
	code := runCommand([]string{"status", "--repository", "owner/repo", "--head", testHead}, &out, &errOut)
	if code != 2 || strings.Contains(out.String(), "wait a minute") || !strings.Contains(out.String(), "tell the owner") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestMalformedAgentTokenIsASetupError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", "https://127.0.0.1:1")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "test-read-token")
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "abc\n")
	var out bytes.Buffer
	code := execute(core.Options{Command: "rerun", Repository: "owner/repo", Head: testHead}, &out, &out)
	if code != 2 || !strings.Contains(out.String(), "no agent token") || strings.Contains(out.String(), "may have been applied") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestWaitRejectsOverflowTimeout(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runCommand([]string{"wait", "--timeout", "1e20", "--json"}, &out, &errOut); code != 2 || !json.Valid(out.Bytes()) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestFlagErrorsDoNotExposeTokens(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "privateValue")
	var out, errOut bytes.Buffer
	if code := runCommand([]string{"wait", "--timeout", "privateValue", "--json"}, &out, &errOut); code != 2 || !json.Valid(out.Bytes()) || strings.Contains(out.String()+errOut.String(), "privateValue") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
}
