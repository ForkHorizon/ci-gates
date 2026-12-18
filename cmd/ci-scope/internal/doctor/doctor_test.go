// Tests agent restart safety and LaunchAgent parsing.
package doctor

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

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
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
	code := Doctor(core.Server{Base: ts.URL}, nil, core.Options{RestartAgent: true}, &out, nil)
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
	code := Doctor(core.Server{Base: ts.URL}, nil, core.Options{RestartAgent: true}, &out, nil)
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
	if lines := ErrorLog(nil); len(lines) != 1 || !strings.Contains(lines[0], "missing") {
		t.Fatalf("missing log: %v", lines)
	}
	path := filepath.Join(home, "Library/Logs/CI-Scope/agent.err.log")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("token: ghp_abcdefghijklmnopqrstuvwxyz0123456789\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join(ErrorLog(nil), "\n")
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
			_ = Doctor(core.Server{Base: ts.URL}, nil, core.Options{RestartAgent: true}, &out, nil)
			if (restarts == 1) != tc.restart {
				t.Fatalf("restarts=%d output=%q", restarts, out.String())
			}
		})
	}
}

func TestRefusedRestartLeavesNoCooldown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
		_, _ = fmt.Fprint(w, `{"unavailable":true}`)
	}))
	defer ts.Close()
	oldLaunch := launchAgentCall
	defer func() { launchAgentCall = oldLaunch }()
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		if op == "kickstart" {
			t.Fatal("kickstart while the server is unavailable")
		}
		return true, "running", ts.URL
	}
	if ok, _, _ := safeKickstart(core.Server{Base: ts.URL}, ts.URL, false); ok {
		t.Fatal("restart was not refused")
	}
	lock, refusal := core.LockRestart()
	if refusal != "" {
		t.Fatalf("refused restart left a cooldown: %s", refusal)
	}
	core.UnlockRestart(lock)
}

func TestRefusalKeepsLockModificationTime(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "Library/Caches/CI-Scope/agent-restart.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("12345.000000000"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
		_, _ = w.Write([]byte(`{"unavailable":true}`))
	}))
	defer ts.Close()
	oldLaunch := launchAgentCall
	defer func() { launchAgentCall = oldLaunch }()
	launchAgentCall = func(string, time.Duration) (bool, string, string) { return true, "running", ts.URL }
	if ok, _, _ := safeKickstart(core.Server{Base: ts.URL}, ts.URL, false); ok {
		t.Fatal("restart was not refused")
	}
	lock, refusal := core.LockRestart()
	if refusal != "" {
		t.Fatalf("refusal started a cooldown: %s", refusal)
	}
	core.UnlockRestart(lock)
}

func doctorRestartCount(t *testing.T, reply func(now, start time.Time) (date time.Time, body string)) (int, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	now := time.Now().UTC().Truncate(time.Second)
	start := now
	oldNow, oldPause, oldLaunch := doctorNow, doctorPause, launchAgentCall
	defer func() { doctorNow, doctorPause, launchAgentCall = oldNow, oldPause, oldLaunch }()
	doctorNow = func() time.Time { return now }
	doctorPause = func(_ context.Context, d time.Duration) bool { now = now.Add(d); return true }
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		date, body := reply(now, start)
		w.Header().Set("Date", date.Format(http.TimeFormat))
		_, _ = fmt.Fprint(w, body)
	}))
	defer ts.Close()
	restarts := 0
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		if op == "kickstart" {
			restarts++
		}
		return true, "running", ts.URL
	}
	var out bytes.Buffer
	_ = Doctor(core.Server{Base: ts.URL}, nil, core.Options{RestartAgent: true}, &out, nil)
	return restarts, out.String()
}

func TestDoctorJudgesAgeByServerDate(t *testing.T) {
	// The Mac clock runs 10 minutes ahead; by the server's clock the agent was seen 10 s ago.
	got, out := doctorRestartCount(t, func(now, _ time.Time) (time.Time, string) {
		server := now.Add(-10 * time.Minute)
		return server, fmt.Sprintf(`{"recent":[],"agentSeenAt":%d}`, server.Add(-10*time.Second).UnixMilli())
	})
	// Both layers judge by the server's clock: the first decision and the fresh check before kickstart.
	if got != 0 || !strings.Contains(out, "agentSeenAt: 10s ago") || !strings.Contains(out, "the agent is alive (heard from within 120s)") {
		t.Fatalf("restarts=%d output=%q", got, out)
	}
	ahead := time.Now().Add(-10 * time.Minute)
	reply := map[string]any{"_date": ahead.UTC().Format(http.TimeFormat), "agentSeenAt": ahead.Add(-10 * time.Second).UnixMilli()}
	if aliveAtServerTime(reply) == "" {
		t.Fatal("fresh check judged age by the local clock")
	}
}

func TestDoctorNullWaitRefusesOnServerFailure(t *testing.T) {
	got, _ := doctorRestartCount(t, func(now, start time.Time) (time.Time, string) {
		if d := now.Sub(start); d >= 20*time.Second && d < 23*time.Second {
			return now, `{"recent":[],"agentSeenAt":null,"unavailable":true}`
		}
		return now, `{"recent":[],"agentSeenAt":null}`
	})
	if got != 0 {
		t.Fatal("restarted although the server was unavailable during the 45 s wait")
	}
}

func TestLaunchStateIsTheServiceState(t *testing.T) {
	out := "gui/501/com.forkhorizon.ci-scope.agent = {\n\tactive count = 1\n\tstate = running\n\tendpoints = {\n\t\tstate = active\n\t}\n\tjob state = uninitialized\n}\n"
	if got := launchState([]byte(out)); got != "running" {
		t.Fatalf("state=%q", got)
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
	if code := Doctor(core.Server{Base: closed}, nil, core.Options{RestartAgent: true}, &out, nil); code == 0 || kicked || !strings.Contains(out.String(), "could not confirm agent contact") {
		t.Fatalf("exit=%d kicked=%v output=%q", code, kicked, out.String())
	}
}
