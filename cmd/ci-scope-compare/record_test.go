// `record`: what is saved, and that no token leaves the process.
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const deviceToken = `r3ad"tok<en`

// device points this process at a server whose replies the test chooses, with a fresh home folder.
func device(t *testing.T, reply func(w http.ResponseWriter, r *http.Request)) (out string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(reply))
	t.Cleanup(server.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", strings.Replace(server.URL, "127.0.0.1", "localhost", 1))
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", deviceToken)
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "agent-token")
	return t.TempDir()
}

func recordDemo(t *testing.T, out string) (code int, said string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code = command(t.Context(), []string{"record", "--repository", "acme/demo", "--out", out}, &stdout, &stderr)
	return code, stdout.String() + stderr.String()
}

func good(w http.ResponseWriter, r *http.Request) string {
	config := map[string]any{"version": json.Number("7"), "ratio": json.Number("1e-7"), "text": "é <&>"}
	sum, _ := digest(config)
	switch r.URL.Path {
	case api + "/projects/config":
		return compact(map[string]any{"config": config, "digest": sum})
	case api + "/projects/baseline":
		return `{"baseline": {"files": []}, "approved": []}`
	case api + "/changes/test-approved":
		return `{"approved": []}`
	}
	w.WriteHeader(http.StatusNotFound)
	return ""
}

func TestRecordSavesTheThreeRepliesAndARunCanUseThem(t *testing.T) {
	var asked []string
	out := device(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path+" "+r.URL.Query().Get("repository")+" "+r.Header.Get(tokenHeader))
		_, _ = w.Write([]byte(good(w, r)))
	})
	code, said := recordDemo(t, out)
	if code != 0 || len(asked) != 3 || strings.Contains(said, deviceToken) {
		t.Fatalf("exit %d, %s, asked %v", code, said, asked)
	}
	for _, one := range asked {
		if !strings.HasPrefix(one, "GET /api/ci/v2/") || !strings.HasSuffix(one, " acme/demo "+deviceToken) {
			t.Errorf("asked %s", one)
		}
	}
	known, err := loadFixture(filepath.Join(out, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(out, "demo", "config.json"))
	if err != nil || !strings.Contains(string(raw), known.config["digest"].(string)) {
		t.Errorf("%v: the digest is not the server's: %v, %s", err, known.config["digest"], raw)
	}
}

func TestRecordNeverShowsOrWritesAToken(t *testing.T) {
	escaped, _ := json.Marshal(deviceToken)
	for name, reply := range map[string]func(w http.ResponseWriter, r *http.Request) string{
		"echoed headers": func(_ http.ResponseWriter, r *http.Request) string {
			return compact(map[string]any{"approved": []any{}, "headers": r.Header})
		},
		"escaped": func(http.ResponseWriter, *http.Request) string {
			return `{"approved": [], "x": ` + string(escaped) + `}`
		},
		"in a key":     func(http.ResponseWriter, *http.Request) string { return `{"approved": [], ` + string(escaped) + `: 1}` },
		"the agent's":  func(http.ResponseWriter, *http.Request) string { return `{"approved": [], "x": "an agent-token"}` },
		"no JSON":      func(http.ResponseWriter, *http.Request) string { return "you sent " + deviceToken },
		"in a refusal": func(w http.ResponseWriter, _ *http.Request) string { w.WriteHeader(500); return deviceToken },
		"in a redirect": func(w http.ResponseWriter, _ *http.Request) string {
			w.Header().Set("Location", "/"+deviceToken)
			w.WriteHeader(302)
			return ""
		},
		"something longer": func(http.ResponseWriter, *http.Request) string {
			return `{"approved": ["` + strings.Repeat("x", maxReply) + `"]}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := device(t, func(w http.ResponseWriter, r *http.Request) {
				text := ""
				if r.URL.Path == api+"/changes/test-approved" { // the last one: the others are good
					text = reply(w, r)
				} else {
					text = good(w, r)
				}
				_, _ = w.Write([]byte(text))
			})
			code, said := recordDemo(t, out)
			if code != 2 || strings.Contains(said, "tok<en") || strings.Contains(said, "agent-token") {
				t.Errorf("exit %d, %s", code, said)
			}
			if left, err := os.ReadDir(out); err != nil || len(left) != 0 {
				t.Errorf("wrote %v %v", left, err)
			}
		})
	}
}

func TestRecordRefusesAWrongDigestAndBadNames(t *testing.T) {
	out := device(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Replace(good(w, r), `"version":7`, `"version":8`, 1)))
	})
	if code, said := recordDemo(t, out); code != 2 || !strings.Contains(said, "digest") {
		t.Errorf("exit %d, %s", code, said)
	}
	for _, name := range []string{"", "demo", "acme/..", "acme/demo/x", "../demo"} {
		var stdout, stderr bytes.Buffer
		if code := command(t.Context(), []string{"record", "--repository", name, "--out", out}, &stdout, &stderr); code != 2 {
			t.Errorf("%q: exit %d", name, code)
		}
	}
}

// Go sends a header it does not know along to another host.
func TestRecordFollowsNoRedirect(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = true
		_, _ = w.Write([]byte(good(w, r)))
	}))
	t.Cleanup(other.Close)
	out := device(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	})
	if code, said := recordDemo(t, out); code != 2 || asked || !strings.Contains(said, "answered 307") {
		t.Errorf("exit %d, %s, asked the other host: %v", code, said, asked)
	}
}
