// Covers restart coordination and quoted credentials from round seven.
package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestShellQuotedArgumentsDoNotExposeCredentials(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "qa'credential")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	cmd := (target{flags: []string{"--root", "/tmp/qa'credential"}}).command("wait")
	if strings.Contains(cmd, "qa") || strings.Contains(cmd, "credential") {
		t.Fatalf("quoted command exposed a credential: %q", cmd)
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
	ok, _, _ := safeKickstart(server{base: ts.URL}, ts.URL, false)
	if !ok || records < 3 {
		t.Fatalf("restart=%v records=%d", ok, records)
	}
}
