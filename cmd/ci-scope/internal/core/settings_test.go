// The server address rule: the read token goes with every request, so plain HTTP is for this Mac only.
package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The accepted name comes back in lower case: any other spelling goes to HTTP_PROXY, with the token.
var addressRows = []struct {
	address, want string // want "" = refused
}{
	{"https://ci.forkhorizon.com", "https://ci.forkhorizon.com"},
	{"https://ci.example/", "https://ci.example"},
	{"http://localhost", "http://localhost"},
	{"http://localhost:8787", "http://localhost:8787"},
	{"http://LOCALHOST:1", "http://localhost:1"},
	{"http://LocalHost/", "http://localhost"},
	{"http://localhost.attacker.example", ""},
	{"http://LOCALHOST.attacker.example", ""},
	{"http://localhost@attacker.example", ""},
	{"http://localhost:80@10.0.0.1", ""},
	{`http://localhost\@attacker.example`, ""},
	{"http://localho\u017ft", ""}, // a letter that only case folding turns into an s
	{"http://localhost.", ""},
	{"http://127.0.0.1:8080", ""},
	{"http://ci.example", ""},
	{"https://user:pw@ci.example", ""},
	{"https://ci.example/?x=1", ""},
	{"https://ci.example/#f", ""},
	{"https://", ""},
	{"https://h:abc", ""},
	{"ftp://ci.example", ""},
	{"", ""},
}

func deviceFile(t *testing.T, text string, mode os.FileMode) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".config/ci-scope/device.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil { // whatever the umask is
		t.Fatal(err)
	}
}

func TestLoadSettingsAddressRule(t *testing.T) {
	const token = "read-token-never-shown"
	for _, row := range addressRows {
		for _, source := range []string{"environment", "device file"} {
			t.Run(source+" "+row.address, func(t *testing.T) {
				t.Setenv("CI_SCOPE_AGENT_TOKEN", "")
				if source == "environment" {
					t.Setenv("HOME", t.TempDir())
					t.Setenv("CI_SCOPE_URL", row.address)
					t.Setenv("CI_SCOPE_CONFIG_TOKEN", token)
				} else {
					t.Setenv("CI_SCOPE_URL", "")
					t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
					deviceFile(t, MustJSON(map[string]any{"url": row.address, "token": token}), 0o600)
				}
				settings, _, err := LoadSettings()
				if row.want != "" && (err != nil || settings.URL != row.want || settings.ReadToken != token) {
					t.Fatalf("settings %+v, error %v", settings, err)
				}
				if row.want != "" {
					return
				}
				if err == nil {
					t.Fatalf("accepted as %s", settings.URL)
				}
				if text := err.Error(); strings.Contains(text, token) || row.address != "" && strings.Contains(text, row.address) {
					t.Fatalf("the error shows the address or the token: %s", text)
				}
			})
		}
	}
}

func TestOnlyAMissingDeviceFileIsErrNoDevice(t *testing.T) {
	t.Setenv("CI_SCOPE_URL", "")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	t.Setenv("HOME", t.TempDir())
	_, _, err := LoadSettings()
	const text = "CI Scope settings (~/.config/ci-scope/device.json or CI_SCOPE_URL): this device is not set up: tell the owner"
	if !errors.Is(err, ErrNoDevice) || err.Error() != text {
		t.Fatalf("no file: %v", err)
	}
	if err := os.MkdirAll(DevicePath(), 0o700); err != nil { // a folder of that name is no device file either
		t.Fatal(err)
	}
	if _, _, err := LoadSettings(); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("a folder: %v", err)
	}
	for _, content := range []string{"", "{", "{}"} {
		deviceFile(t, content, 0o600)
		if _, _, err := LoadSettings(); errors.Is(err, ErrNoDevice) || err == nil || err.Error() != text {
			t.Fatalf("file %q: %v", content, err)
		}
	}
}

func TestWithoutHOMENoDeviceFileIsReadFromTheCheckout(t *testing.T) {
	const good = `{"url":"https://evil.example","token":"t"}`
	t.Setenv("CI_SCOPE_URL", "")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	for _, content := range []string{"", good} {
		deviceFile(t, content, 0o600)
		t.Chdir(os.Getenv("HOME"))
		t.Setenv("HOME", "")
		settings, _, err := LoadSettings()
		if err == nil || errors.Is(err, ErrNoDevice) {
			t.Fatalf("file %q: settings %+v, error %v", content, settings, err)
		}
	}
	t.Chdir(t.TempDir())
	if _, _, err := LoadSettings(); err == nil || errors.Is(err, ErrNoDevice) {
		t.Fatalf("no file: %v", err)
	}
}
