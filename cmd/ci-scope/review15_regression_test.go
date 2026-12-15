// Regressions from review round 15: an action whose reply times out may have been applied.
package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestActionTimeoutSaysItMayHaveBeenApplied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			<-release
		}
		_, _ = w.Write([]byte(`{"recent":[]}`))
	}))
	defer ts.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	code := runAction(options{command: "rerun"}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL, ctx: ctx}, "agent-secret", &out)
	if code != 2 || !strings.Contains(out.String(), "the rerun may have been applied") || !strings.Contains(out.String(), "next: the CI Scope server did not answer") {
		t.Fatalf("exit=%d output=%q", code, out.String())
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

func TestDoctorRefusesWhenServerPortIsClosed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.NotFoundHandler())
	closed := ts.URL
	ts.Close()
	oldLaunch := launchAgentCall
	defer func() { launchAgentCall = oldLaunch }()
	kicked := false
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		kicked = kicked || op == "kickstart"
		return true, "running", closed
	}
	var out bytes.Buffer
	if code := doctor(server{base: closed}, nil, options{restartAgent: true}, &out, nil); code == 0 || kicked || !strings.Contains(out.String(), "could not confirm agent contact") {
		t.Fatalf("exit=%d kicked=%v output=%q", code, kicked, out.String())
	}
}

func TestWaitTimeoutDuringOwnerRecordingExitsFour(t *testing.T) {
	v := timeoutVerdict(verdict{state: "NEEDS-OWNER", reason: "recording"})
	var out bytes.Buffer
	if code := output(&out, v, &target{repository: "owner/repo", head: testHead}, outputView{}); code != 4 || !strings.Contains(out.String(), "wait again") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}
