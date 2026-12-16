// Tests flag parsing and the next: line of the ci-scope command.
package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
	if err != nil || got.repository != "owner/repo" || !got.json || got.head != testHead {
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
	if v := timeoutVerdict(verdict{}); v.state != "ERROR" || v.code != 0 || exitCodes[v.state] != 2 || v.reason != "server" {
		t.Fatalf("no server answer reported as %#v", v)
	}
	job := map[string]any{"id": "job", "status": "cancelled", "report": map[string]any{"status": "cancelled"}}
	if got, ambiguous := canceledCandidate([]map[string]any{job}, nil, 1, 1); ambiguous || got == nil || !cancelledWhileRunning(got) {
		t.Fatalf("quick running cancel: got=%v ambiguous=%v", got, ambiguous)
	}
}
