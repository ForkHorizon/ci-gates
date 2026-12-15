// Regressions from review round 17: readable paths, the 90 s boundary, usage errors, refusals, resets, log tails.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPathsAndBranchesWithNumbersStayReadable(t *testing.T) {
	for _, text := range []string{
		"tests/integration/test_api_2024_v1.py failed: assert 1 == 2",
		"FAIL github.com/acme/service1/internal/pkg2024/parser [build failed]",
		"feature/JIRA-12345-implement-something-long",
	} {
		if got := redact(text, nil); got != text {
			t.Fatalf("%q became %q", text, got)
		}
	}
	if got := redactLog("key x9Kq2Lm7Pz4Rt8Vw1Yb6Nc3Hd5Fg0Js2Ak", nil); got != "key [redacted]" {
		t.Fatalf("random token kept: %q", got)
	}
}

func TestFailedBoundaryProbeKeepsNotTracked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	poll := func(time.Duration) (verdict, map[string]any, error) {
		if now.Sub(start) >= 90*time.Second {
			return verdict{}, nil, errors.New("down")
		}
		return verdict{state: "NOT-TRACKED"}, map[string]any{}, nil
	}
	code := waitLoop(options{timeout: 300}, target{repository: "owner/repo", head: testHead}, &bytes.Buffer{}, waitServices{clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }}, poll: poll, restart: func(context.Context) {}})
	if code != 5 || now.Sub(start) > 95*time.Second {
		t.Fatalf("exit=%d elapsed=%s", code, now.Sub(start))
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

func TestResetAfterActionWasSentMayHaveBeenApplied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		_, _ = w.Write([]byte(`{"recent":[]}`))
	}))
	defer ts.Close()
	var out bytes.Buffer
	code := runAction(options{command: "rerun"}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, "agent-secret", &out)
	if code != 2 || !strings.Contains(out.String(), "the rerun may have been applied") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	base := closed.URL
	closed.Close()
	out.Reset()
	if runAction(options{command: "rerun"}, target{repository: "owner/repo", head: testHead}, server{base: base}, "agent-secret", &out); !strings.Contains(out.String(), "cannot reach the CI Scope server") {
		t.Fatalf("closed port: %q", out.String())
	}
}

func TestDoctorLogTailMasksConfiguredSecrets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "Library/Logs/CI-Scope/agent.err.log")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("connect failed with plainsecret42 header\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(errorLog([]string{"plainsecret42"}), "\n"); strings.Contains(got, "plainsecret42") {
		t.Fatalf("configured secret in log tail: %q", got)
	}
}
