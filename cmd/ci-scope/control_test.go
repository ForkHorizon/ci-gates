// Tests action outcomes, attribution, and output safety.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/action"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestRerunReportsAcceptedQueueAndExitsZero(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get(core.AgentHeader) != "agent-secret" {
			t.Errorf("agent token missing from action request")
		}
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprint(w, `{"requeued":1,"interrupted":0}`)
		default:
			calls++
			_, _ = fmt.Fprintf(w, `{"recent":[{"id":"job","repository":"owner/repo","headSha":%q,"status":"queued","createdAt":1}]}`, testHead)
		}
	}))
	defer ts.Close()
	api := core.Server{Base: ts.URL, Read: "read"}
	var output bytes.Buffer
	target := core.Target{Repository: "owner/repo", Head: testHead}
	code := action.RunAction(core.Options{Command: "rerun"}, target, api, "agent-secret", &output)
	if code != 0 || !strings.Contains(output.String(), "CI Scope: QUEUED — check restarted") {
		t.Fatalf("exit=%d output=%q", code, output.String())
	}
	if calls != 1 {
		t.Fatalf("follow-up job read count=%d", calls)
	}
}

func TestAcceptedCancelAttributesQueuedTransition(t *testing.T) {
	requests := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprint(w, `{"cancelled":1,"matched":1}`)
			return
		}
		requests++
		status := "queued"
		if requests > 1 {
			status = "cancelled"
		}
		_, _ = fmt.Fprintf(w, `{"recent":[{"id":"job","repository":"owner/repo","headSha":%q,"status":%q,"createdAt":1}]}`, testHead, status)
	}))
	defer ts.Close()
	var output bytes.Buffer
	code := action.RunAction(core.Options{Command: "cancel"}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, "agent", &output)
	if code != 0 || !strings.Contains(output.String(), "CI Scope: CANCELLED — check cancelled") {
		t.Fatalf("exit=%d output=%q", code, output.String())
	}
}

func TestOutputJsonIsValid(t *testing.T) {
	var buf bytes.Buffer
	if code := core.Output(&buf, core.Verdict{State: "PASSED", Detail: "ok"}, nil, core.OutputView{Reply: nil, Now: 1, JSON: true}); code != 0 {
		t.Fatalf("exit=%d", code)
	}
	var payload map[string]any
	if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
}

func TestActionWithoutAgentTokenDoesNotReadServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CI_SCOPE_URL", "")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "")
	path := filepath.Join(home, ".config/ci-scope/device.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"url":"https://127.0.0.1:1","token":"read"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	for _, command := range []string{"rerun", "cancel"} {
		output.Reset()
		code := execute(core.Options{Command: command, Repository: "owner/repo", Head: testHead}, &output, &output)
		if code != 2 || !strings.Contains(output.String(), "this device has no agent token") {
			t.Fatalf("%s: exit=%d output=%q", command, code, output.String())
		}
	}
}

func TestActionRefusalStatusCodes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		status, code int
		want, error  string
	}{{404, 5, "NOT-TRACKED", "agent_control_not_configured"}, {401, 2, "agent token", "agent_control_not_configured"}, {503, 2, "not configured", "agent_control_not_configured"}, {503, 2, "temporarily unavailable", "local_gate_control_unavailable"}} {
		t.Run(fmt.Sprint(tc.status, tc.error), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"error":%q}`, tc.error)
			}))
			defer ts.Close()
			var output bytes.Buffer
			code := action.RunAction(core.Options{Command: "rerun"}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, "agent-secret", &output)
			if code != tc.code || !strings.Contains(output.String(), tc.want) {
				t.Fatalf("exit=%d output=%q", code, output.String())
			}
			if strings.Contains(output.String(), "agent-secret") {
				t.Fatal("token leaked")
			}
		})
	}
}

func TestActionOutcomeTable(t *testing.T) {
	for _, tc := range []struct{ command, body, status, stopping, want string }{
		{"rerun", `{"requeued":1,"interrupted":0}`, "queued", "", "QUEUED — check restarted"},
		{"rerun", `{"requeued":0,"interrupted":1}`, "running", "restart", "RUNNING — restart requested"},
		{"rerun", `{"requeued":0,"interrupted":0}`, "queued", "", "QUEUED — already queued"},
		{"rerun", `{"requeued":0,"interrupted":0}`, "running", "restart", "RUNNING — already restarting"},
		{"rerun", `{"requeued":0,"interrupted":0}`, "running", "cancel", "RUNNING — being stopped"},
		{"cancel", `{"cancelled":1,"matched":1}`, "cancelled", "", "CANCELLED — check cancelled"},
		{"cancel", `{"cancelled":1,"matched":1}`, "running", "cancel", "RUNNING — cancel requested"},
		{"cancel", `{"cancelled":0,"matched":0}`, "succeeded", "", "PASSED — nothing to cancel"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			reads := 0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					w.WriteHeader(202)
					_, _ = fmt.Fprint(w, tc.body)
					return
				}
				reads++
				status, stopping := tc.status, tc.stopping
				if tc.command == "cancel" && reads == 1 {
					status, stopping = "queued", ""
				}
				_, _ = fmt.Fprintf(w, `{"recent":[{"id":"job","repository":"owner/repo","headSha":%q,"status":%q,"stopping":%q,"createdAt":1}],"agentSeenAt":1}`, testHead, status, stopping)
			}))
			defer ts.Close()
			var out bytes.Buffer
			code := action.RunAction(core.Options{Command: tc.command}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, "agent", &out)
			if code != 0 || !strings.Contains(out.String(), tc.want) {
				t.Fatalf("exit=%d output=%q", code, out.String())
			}
		})
	}
}

func TestJSONRedactsBeforeEncodingAndPreservesHead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_AGENT_TOKEN", `secret"with-quote`)
	var out bytes.Buffer
	v := core.Verdict{State: "PASSED", Detail: `secret"with-quote`, Job: map[string]any{"headSha": testHead, "agentToken": "short-secret"}}
	core.Output(&out, v, &core.Target{Head: testHead}, core.OutputView{Reply: nil, Now: 1, JSON: true})
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	job := payload["job"].(map[string]any)
	if job["headSha"] != testHead || job["agentToken"] != "[redacted]" || strings.Contains(out.String(), "secret") {
		t.Fatalf("output=%q", out.String())
	}
}

func TestAcceptedRerunWhenFollowupFails(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(202)
			_, _ = fmt.Fprint(w, `{"requeued":1,"interrupted":0}`)
			return
		}
		w.WriteHeader(503)
	}))
	defer ts.Close()
	var out bytes.Buffer
	code := action.RunAction(core.Options{Command: "rerun"}, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, "agent", &out)
	if code != 0 || !strings.Contains(out.String(), "QUEUED — check restarted") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestOwnerLookupUsesJobRepositoryAndPropagatesFailure(t *testing.T) {
	var got string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query().Get("repository")
		w.WriteHeader(503)
	}))
	defer ts.Close()
	reply := map[string]any{"recent": []any{map[string]any{"repository": "Owner/Repo", "headSha": testHead, "status": "failed"}}}
	_, err := core.RequestRowsForFailure(reply, core.Target{Repository: "owner/repo", Head: testHead}, core.Server{Base: ts.URL}, time.Second)
	if err == nil || got != "Owner/Repo" {
		t.Fatalf("err=%v repository=%q", err, got)
	}
}

func TestCancelAttributionRejectsConcurrentRerunsAndExtraJobs(t *testing.T) {
	old := map[string]any{"id": "one", "status": "running", "attempts": 1}
	changed := map[string]any{"id": "one", "status": "cancelled", "attempts": 2}
	if _, ambiguous := action.CanceledCandidate([]map[string]any{changed}, []map[string]any{old}, 1, 1); !ambiguous {
		t.Fatal("rerun must not be attributed to cancel")
	}
	other := map[string]any{"id": "two", "status": "running"}
	changed["attempts"] = 1
	if _, ambiguous := action.CanceledCandidate([]map[string]any{changed, other}, []map[string]any{old, other}, 1, 2); !ambiguous {
		t.Fatal("concurrent actionable jobs must not be attributed to one cancel")
	}
}
