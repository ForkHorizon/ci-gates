// Tests when doctor restarts the agent: refusals, endpoint identity and the restart cooldown.
package doctor

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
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
			_ = Doctor(core.Server{Base: ts.URL}, nil, core.Options{RestartAgent: true}, &out, nil)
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

func TestRestartRefreshesCooldownAtKickstart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
		_, _ = fmt.Fprintf(w, `{"recent":[],"agentSeenAt":%d}`, time.Now().Add(-5*time.Minute).UnixMilli())
	}))
	defer ts.Close()
	oldLaunch, oldRecord := launchAgentCall, recordRestartCall
	defer func() { launchAgentCall, recordRestartCall = oldLaunch, oldRecord }()
	records := 0
	recordRestartCall = func(*os.File) error { records++; return nil }
	launchAgentCall = func(op string, _ time.Duration) (bool, string, string) {
		if op == "kickstart" && records < 2 {
			t.Fatal("cooldown was not refreshed before kickstart")
		}
		return true, "running", ts.URL
	}
	ok, _, _ := safeKickstart(core.Server{Base: ts.URL}, ts.URL, false)
	if !ok || records < 3 {
		t.Fatalf("restart=%v records=%d", ok, records)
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
	ok, _, _ := safeKickstart(core.Server{Base: ts.URL}, ts.URL, false)
	if ok || kicked {
		t.Fatal("restarted after agent reconnected during coordination")
	}
}

func TestFreshCheckNullContactNeedsTheGraceWait(t *testing.T) {
	calls := 0
	got, _ := doctorRestartCount(t, func(now, _ time.Time) (time.Time, string) {
		calls++
		if calls == 1 {
			return now, fmt.Sprintf(`{"recent":[],"agentSeenAt":%d}`, now.Add(-121*time.Second).UnixMilli())
		}
		return now, `{"recent":[],"agentSeenAt":null}`
	})
	if got != 0 {
		t.Fatal("kickstart on null contact without the 45 s wait")
	}
}
