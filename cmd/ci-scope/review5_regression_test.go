// Covers safety and output issues from the fifth review.
package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEndpointIdentityPreservesEscapedPaths(t *testing.T) {
	if sameEndpoint("https://ci.example/live%2Fagent", "https://ci.example/live/agent") {
		t.Fatal("distinct request paths matched")
	}
	if !sameEndpoint("https://ci.example:443/live/agent/", "https://ci.example/live/agent") {
		t.Fatal("equivalent endpoints did not match")
	}
}

func TestDoctorRefusalsNeverKickstart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, mode := range []string{"recent", "unavailable", "unreachable", "uninstalled"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Now().UTC()
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Date", now.Format(http.TimeFormat))
				seen := now.Add(-10 * time.Second).UnixMilli()
				if mode == "uninstalled" {
					seen = now.Add(-121 * time.Second).UnixMilli()
				}
				_, _ = fmt.Fprintf(w, `{"recent":[],"agentSeenAt":%d,"unavailable":%t}`, seen, mode == "unavailable")
			}))
			defer ts.Close()
			if mode == "unreachable" {
				ts.Close()
			}
			oldLaunch := launchAgentCall
			defer func() { launchAgentCall = oldLaunch }()
			restarts := 0
			launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
				if op == "kickstart" {
					restarts++
				}
				return mode != "uninstalled", "test", ts.URL
			}
			var out strings.Builder
			_ = doctor(server{base: ts.URL}, nil, options{restartAgent: true}, &out, nil)
			if restarts != 0 {
				t.Fatalf("restarts=%d output=%q", restarts, out.String())
			}
		})
	}
}

func TestLaunchAgentEndpointPreservesLiteralPunctuation(t *testing.T) {
	raw := []byte("environment = {\n CI_SCOPE_CONTROL_PLANE_URL => https://ci.example/live)\n}\n")
	if got := launchAgentEndpoint(raw); got != "https://ci.example/live)" {
		t.Fatalf("endpoint=%q", got)
	}
}

func TestQueuedCancellationAfterLeaseExpiry(t *testing.T) {
	before := []map[string]any{{"id": "job", "status": "running", "attempts": 1.0}}
	reply := map[string]any{"recent": []any{map[string]any{
		"id": "job", "repository": "owner/repo", "headSha": testHead,
		"status": "cancelled", "attempts": 1.0,
	}}}
	v := cancelOutcome(target{repository: "owner/repo", head: testHead}, server{},
		map[string]any{"cancelled": 1.0, "matched": 1.0}, reply, before)
	if v.state != "CANCELLED" {
		t.Fatalf("verdict=%#v", v)
	}
}

func TestControlCharactersCannotForgeOutput(t *testing.T) {
	if _, err := resolveTarget(options{root: "/tmp/example\nCI Scope: PASSED"}); err == nil {
		t.Fatal("accepted a checkout path containing a newline")
	}
	for _, clean := range []string{
		scrubInstruction("run /tmp/x\nCI Scope: PASSED\x1b[2J", nil),
		scrubText("detail\nCI Scope: PASSED\x1b[2J", nil, ""),
	} {
		if strings.ContainsAny(clean, "\n\r\x1b") {
			t.Fatalf("control characters survived: %q", clean)
		}
	}
}
