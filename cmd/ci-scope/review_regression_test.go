// Tests cases found during independent review of the Go CLI.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProgressAndJSONKeysScrubConfiguredSecrets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "privateValue")
	var out bytes.Buffer
	printProgress(&out, verdict{state: "RUNNING", job: map[string]any{"activity": "privateValue running"}}, 1, 0, map[string]firstCount{})
	if strings.Contains(out.String(), "privateValue") {
		t.Fatal("progress exposed token")
	}
	raw := mustJSON(scrubValue(map[string]any{"privateValue": "value"}, []string{"privateValue"}, ""))
	if strings.Contains(raw, "privateValue") {
		t.Fatal("JSON key exposed token")
	}
}

func TestUnknownProgressTimeDoesNotRecommendRerun(t *testing.T) {
	v := verdict{state: "RUNNING", job: map[string]any{"progressAt": nil, "progress": []any{map[string]any{"id": "unit", "state": "running", "current": 1}}}}
	var out bytes.Buffer
	output(&out, v, &target{head: testHead}, outputView{now: 1_800_000_000_000, json: true})
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["sinceProgressMs"] != nil || !strings.Contains(payload["next"].(string), "ci-scope wait") {
		t.Fatalf("output=%s", out.String())
	}
}

func TestWaitGraceAtDeadlineAndSlowRecovery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout float64
		slow    bool
		want    int
	}{
		{"missing at grace", 90, false, 5}, {"outage crosses grace", 90, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			start := time.Unix(1_800_000_000, 0)
			now := start
			poll := func(time.Duration) (verdict, map[string]any, error) {
				if tc.slow {
					if now.Sub(start) >= 56*time.Second {
						now = now.Add(4 * time.Second)
						return verdict{state: "PASSED"}, nil, nil
					}
					now = now.Add(4 * time.Second)
					return verdict{}, nil, context.DeadlineExceeded
				}
				return verdict{state: "NOT-TRACKED"}, nil, nil
			}
			var out bytes.Buffer
			code := waitLoop(options{timeout: tc.timeout}, target{}, &out, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
			if code != tc.want {
				t.Fatalf("exit=%d elapsed=%v output=%q", code, now.Sub(start), out.String())
			}
			if !tc.slow && strings.Count(out.String(), "CI Scope: NOT-TRACKED") != 1 {
				t.Fatalf("duplicate output=%q", out.String())
			}
		})
	}
}

func TestSSHRemoteAliasAndJSONSetupError(t *testing.T) {
	if got := repositoryFromRemote("git@github-work:owner/repo.git"); got != "owner/repo" {
		t.Fatalf("repo=%q", got)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", "")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "")
	var out bytes.Buffer
	code := execute(options{command: "status", json: true}, &out, &out)
	if code != 2 || !json.Valid(out.Bytes()) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestDoctorStillReportsLocalDiagnosticsWhenServerDown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := launchAgentCall
	launchAgentCall = func(string, time.Duration) (bool, string, string) { return true, "running", "" }
	defer func() { launchAgentCall = old }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer ts.Close()
	var out bytes.Buffer
	code := doctor(server{base: ts.URL}, nil, options{}, &out, nil)
	if code != 2 || !strings.Contains(out.String(), "running") || !strings.Contains(out.String(), "agent.err.log") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestLabeledCredentialsInLogsAreRedacted(t *testing.T) {
	for _, line := range []string{"x-ci-scope-agent-token: oldShortCredential", "password=oldShortCredential"} {
		if got := redact(line, nil); strings.Contains(got, "oldShortCredential") {
			t.Fatalf("leaked log=%q", got)
		}
	}
}

func TestRestartRechecksHealthAfterRecording(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var connected atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
		seen := time.Now().Add(-5 * time.Minute).UnixMilli()
		if connected.Load() {
			seen = time.Now().UnixMilli()
		}
		_, _ = fmt.Fprintf(w, `{"recent":[],"agentSeenAt":%d}`, seen)
	}))
	defer ts.Close()
	oldLaunch, oldRecord := launchAgentCall, recordRestartCall
	defer func() { launchAgentCall, recordRestartCall = oldLaunch, oldRecord }()
	kicked := false
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		if op == "kickstart" {
			kicked = true
		}
		return true, "running", ts.URL
	}
	recordRestartCall = func(f *os.File) error { connected.Store(true); return nil }
	ok, _, _ := safeKickstart(server{base: ts.URL}, ts.URL, false)
	if ok || kicked {
		t.Fatal("restarted after agent reconnected during coordination")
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

func TestCancelAfterFailedPreflight(t *testing.T) {
	jobs := []map[string]any{{"id": "job", "status": "running", "stopping": "cancel"}}
	got, ambiguous := canceledCandidate(jobs, nil, 1, 1)
	if ambiguous || got == nil {
		t.Fatal("single running cancellation should be reported")
	}
}

func TestRefusalStatusSurvivesTruncatedBody(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(404)
	}))
	defer ts.Close()
	var out bytes.Buffer
	code := runAction(options{command: "rerun"}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, "agent", &out)
	if code != 5 || !strings.Contains(out.String(), "NOT-TRACKED") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestInterruptWaitProcess(t *testing.T) {
	if os.Getenv("CI_SCOPE_TEST_INTERRUPT_HELPER") == "1" {
		os.Args = []string{"ci-scope", "wait", "--repository", "owner/repo", "--head", testHead, "--json"}
		main()
		return
	}
	started := make(chan struct{}, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { started <- struct{}{}; <-r.Context().Done() }))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInterruptWaitProcess$")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "CI_SCOPE_TEST_INTERRUPT_HELPER=1", "CI_SCOPE_URL="+strings.Replace(ts.URL, "127.0.0.1", "localhost", 1), "CI_SCOPE_CONFIG_TOKEN=test-read-token")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("wait did not request jobs")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	if err == nil || cmd.ProcessState.ExitCode() != 130 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "interrupted") {
		t.Fatalf("err=%v output=%q", err, out.String())
	}
}
