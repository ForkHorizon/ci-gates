// Tests agent restart safety and LaunchAgent parsing.
package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDoctorRestartRefusesWhenAgentIsRecent(t *testing.T) {
	calls := []string{}
	restore := launchAgentCall
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		calls = append(calls, op)
		return true, "running", testEndpoint
	}
	defer func() { launchAgentCall = restore }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
		_, _ = fmt.Fprintf(w, `{"recent":[],"agentSeenAt":%d}`, time.Now().Add(-10*time.Second).UnixMilli())
	}))
	defer ts.Close()
	previousEndpoint := testEndpoint
	testEndpoint = ts.URL
	defer func() { testEndpoint = previousEndpoint }()
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	code := doctor(server{base: ts.URL}, nil, options{restartAgent: true}, &out, nil)
	if code != 2 || strings.Contains(strings.Join(calls, ","), "kickstart") || !strings.Contains(out.String(), "agent is alive") {
		t.Fatalf("exit=%d calls=%v output=%q", code, calls, out.String())
	}
}

func TestDoctorRestartNeedsValidHealthReply(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	calls := []string{}
	restore := launchAgentCall
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		calls = append(calls, op)
		return true, "not running", testEndpoint
	}
	defer func() { launchAgentCall = restore }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
		_, _ = fmt.Fprint(w, `{"recent":[]}`)
	}))
	defer ts.Close()
	var out bytes.Buffer
	code := doctor(server{base: ts.URL}, nil, options{restartAgent: true}, &out, nil)
	if code != 2 || strings.Contains(strings.Join(calls, ","), "kickstart") {
		t.Fatalf("exit=%d calls=%v output=%q", code, calls, out.String())
	}
}

func TestLaunchAgentEndpointUsesExplicitEnvironmentBlock(t *testing.T) {
	got := launchAgentEndpoint([]byte("gui/501/example = {\n  environment = {\n    CI_SCOPE_CONTROL_PLANE_URL => \"https://ci.example\"\n  }\n}\n"))
	if got != "https://ci.example" {
		t.Fatalf("endpoint=%q", got)
	}
}

var testEndpoint = "https://ci.example"

func TestDoctorLogTailRedactsTokensAndHandlesMissingFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if lines := errorLog(nil); len(lines) != 1 || !strings.Contains(lines[0], "missing") {
		t.Fatalf("missing log: %v", lines)
	}
	path := filepath.Join(home, "Library/Logs/CI-Scope/agent.err.log")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("token: ghp_abcdefghijklmnopqrstuvwxyz0123456789\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join(errorLog(nil), "\n")
	if strings.Contains(lines, "ghp_") || !strings.Contains(lines, "[redacted]") {
		t.Fatalf("log=%q", lines)
	}
}

var doctorSafetyCases = []struct {
	name                                                             string
	seen                                                             int
	installed, unavailable, unreachable, contactDuringGrace, restart bool
}{
	{"recent", 10, true, false, false, false, false},
	{"stale", 121, true, false, false, false, true},
	{"null then contact", 0, true, false, false, true, false},
	{"null for grace", 0, true, false, false, false, true},
	{"unavailable", 121, true, true, false, false, false},
	{"unreachable", 121, true, false, true, false, false},
	{"not installed", 121, false, false, false, false, false},
}

func TestDoctorRestartSafetyMatrix(t *testing.T) {
	for _, tc := range doctorSafetyCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			now := time.Now().UTC().Truncate(time.Second)
			start := now
			oldNow, oldPause, oldLaunch := doctorNow, doctorPause, launchAgentCall
			defer func() { doctorNow, doctorPause, launchAgentCall = oldNow, oldPause, oldLaunch }()
			doctorNow = func() time.Time { return now }
			doctorPause = func(_ context.Context, d time.Duration) bool { now = now.Add(d); return true }
			calls, restarts := 0, 0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.Header().Set("Date", now.Format(http.TimeFormat))
				if tc.unreachable {
					w.WriteHeader(503)
					return
				}
				seen := "null"
				if tc.seen > 0 {
					seen = fmt.Sprint(now.Add(-time.Duration(tc.seen) * time.Second).UnixMilli())
				}
				if tc.contactDuringGrace && now.Sub(start) >= 40*time.Second {
					seen = fmt.Sprint(now.UnixMilli())
				}
				_, _ = fmt.Fprintf(w, `{"recent":[],"agentSeenAt":%s,"unavailable":%t}`, seen, tc.unavailable)
			}))
			defer ts.Close()
			launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
				if op == "kickstart" {
					if tc.seen == 0 && now.Sub(start) < 45*time.Second {
						t.Fatalf("kickstart after %s of null contact", now.Sub(start))
					}
					restarts++
					return true, "running", ts.URL
				}
				return tc.installed, "installed", ts.URL
			}
			var out bytes.Buffer
			_ = doctor(server{base: ts.URL}, nil, options{restartAgent: true}, &out, nil)
			if (restarts == 1) != tc.restart {
				t.Fatalf("restarts=%d output=%q", restarts, out.String())
			}
		})
	}
}
