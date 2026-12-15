// Tests boundary and credential cases found during the third review.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaitProbesAtGraceBoundary(t *testing.T) {
	for _, outage := range []bool{false, true} {
		start := time.Unix(1_800_000_000, 0)
		now := start
		poll := func(time.Duration) (verdict, map[string]any, error) {
			elapsed := now.Sub(start)
			if outage && elapsed < 60*time.Second {
				return verdict{}, nil, context.DeadlineExceeded
			}
			if !outage && elapsed < 90*time.Second {
				return verdict{state: "NOT-TRACKED"}, nil, nil
			}
			return verdict{state: "PASSED"}, nil, nil
		}
		var out bytes.Buffer
		code := waitLoop(options{timeout: 120, json: true}, target{}, &out, waitServices{
			clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
			poll:  poll, restart: func(context.Context) {},
		})
		if code != 0 {
			t.Fatalf("outage=%v exit=%d output=%q", outage, code, out.String())
		}
	}
}

func TestMalformedJobsAndEmptyOwnerRequests(t *testing.T) {
	v := classify(map[string]any{"recent": []any{nil}}, target{repository: "owner/repo", head: testHead}, 1, nil)
	if v.state != "ERROR" || v.reason != "server" {
		t.Fatalf("verdict=%#v", v)
	}
	var out bytes.Buffer
	output(&out, verdict{state: "PASSED"}, &target{head: testHead}, outputView{json: true})
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["ownerRequests"].([]any); !ok {
		t.Fatalf("ownerRequests=%v", payload["ownerRequests"])
	}
}

func TestEscapedAndRotatedCredentialsStayRedacted(t *testing.T) {
	secret := `abc"xyz`
	encoded, _ := json.Marshal(secret)
	if got := redact(string(encoded), []string{secret}); strings.Contains(got, `abc\"xyz`) {
		t.Fatalf("leaked %q", got)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CI_SCOPE_URL", "")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "")
	path := filepath.Join(home, ".config/ci-scope/device.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "changes/status") {
			_, _ = fmt.Fprint(w, `{"requests":[]}`)
			return
		}
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		_, _ = fmt.Fprintf(w, `{"recent":[{"id":"job","repository":"owner/repo","headSha":%q,"status":"failed","report":{"summary":"privateOldValue","checks":[]}}]}`, testHead)
	}))
	defer ts.Close()
	device := fmt.Sprintf(`{"url":%q,"token":"privateOldValue","agentToken":"agentValue"}`, strings.Replace(ts.URL, "127.0.0.1", "localhost", 1))
	if err := os.WriteFile(path, []byte(device), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code := execute(options{command: "status", repository: "owner/repo", head: testHead, json: true}, &out, &out)
	if code != 1 || strings.Contains(out.String(), "privateOldValue") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestExplicitRepositoryRequiresVerifiableOrigin(t *testing.T) {
	dir := t.TempDir()
	if _, err := git(dir, "init"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveTarget(options{root: dir, repository: "owner/other"}); err == nil {
		t.Fatal("unverified repository accepted")
	}
}

func TestCompletedCancelAfterClaimWithoutStopping(t *testing.T) {
	before := []map[string]any{{"id": "job", "status": "queued", "attempts": 0.0}}
	after := []map[string]any{{"id": "job", "status": "cancelled", "attempts": 1.0, "leasedAt": 123.0, "report": map[string]any{}}}
	if job, ambiguous := canceledCandidate(after, before, 1, 1.0); job == nil || ambiguous {
		t.Fatal("completed cancellation was not recognized")
	}
}
