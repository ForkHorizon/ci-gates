// Load: the client a run gets from the device's settings.
package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The other tests replace the transport; this one uses the client as a run does, over a real socket.
func TestLoadGivesAWorkingClient(t *testing.T) {
	f := newFake()
	ts := httptest.NewServer(f)
	defer ts.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", strings.Replace(ts.URL, "127.0.0.1", "LOCALHOST", 1)+"/")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", testToken)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.FetchRun(context.Background(), repo, 0); err != nil {
		t.Fatal(err)
	}
	if call := f.calls[configRoute][0]; call.token != testToken || call.uri != configRoute+"?repository="+repo {
		t.Fatalf("call = %+v", call)
	}
}

func TestLoadHidesTheDevicesOtherToken(t *testing.T) {
	const agent = "agent-token-of-this-device"
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", "http://localhost:1")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", testToken)
	t.Setenv("CI_SCOPE_AGENT_TOKEN", agent)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("refused for " + agent)
	}}
	_, err = c.OpenTestRequest(context.Background(), repo, nil, "why")
	wantError(t, err, Unavailable, "refused for [redacted]")
}

func TestLoadTellsAMissingDeviceFromABrokenOne(t *testing.T) {
	const good = `{"url":"https://ci.example","token":"` + testToken + `"}`
	for name, test := range map[string]struct {
		file string // "" for none
		mode os.FileMode
		kind Kind
		text string
	}{
		"no file":           {"", 0, Unavailable, "this device is not set up: missing "},
		"readable by all":   {good, 0o644, Failed, "chmod 600"},
		"not JSON":          {"{", 0o600, Failed, "tell the owner"},
		"empty object":      {"{}", 0o600, Failed, "tell the owner"},
		"address not https": {`{"url":"http://localhost.evil.example","token":"` + testToken + `"}`, 0o600, Failed, "malformed URL or read token"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CI_SCOPE_URL", "")
			t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
			path := filepath.Join(home, ".config/ci-scope/device.json")
			if test.file != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(test.file), test.mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, test.mode); err != nil { // whatever the umask is
					t.Fatal(err)
				}
			}
			c, err := Load()
			if c != nil {
				t.Fatal("got a client")
			}
			wantError(t, err, test.kind, test.text)
			if test.file == "" && err.Error() != test.text+path {
				t.Fatalf("text = %q", err)
			}
		})
	}
}
