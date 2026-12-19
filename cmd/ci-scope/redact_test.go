// Tests redaction of tokens and long names in command output.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/doctor"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/wait"
)

func TestStatusKeepsLongNamesAndRedactsTokens(t *testing.T) {
	text := "FAIL internal/server/handlers_test.go:123 ForkHorizon/a-really-long-repository-name-here feature/some-very-long-branch-name-for-tests"
	if got := core.Redact(text, nil); got != text {
		t.Fatalf("ordinary values hidden: %q", got)
	}
	for _, secret := range []string{"x9Kq2Lm7Pz4Rt8Vw1Yb6Nc3Hd5Fg0Js2Ak", "ghp_shortbutprefixed", "aGVsbG8gd29ybGQ0MTIzNDU2Nzg5MGFiY2Rl"} {
		if got := core.RedactLog("log "+secret, nil); got != "log [redacted]" {
			t.Fatalf("token-like value kept: %q", got)
		}
	}
}

func TestNextCommandKeepsPrefixLikeNames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tg := core.Target{Repository: "acme/sk-api", Head: testHead, Flags: []string{"--root", "/Users/me/Basic Projects/app", "--repository", "acme/sk-api"}}
	got := core.ScrubInstruction(tg.Command("wait"), nil)
	if !strings.Contains(got, "'/Users/me/Basic Projects/app'") || !strings.Contains(got, "acme/sk-api") {
		t.Fatalf("command was rewritten: %q", got)
	}
	if got := core.ScrubInstruction("run x --root /p/tok-abc", []string{"tok-abc"}); strings.Contains(got, "tok-abc") {
		t.Fatalf("configured secret kept: %q", got)
	}
}

func TestCredentialPrefixesOnlyAtWordStart(t *testing.T) {
	for _, text := range []string{"disk-space check failed", "flask-app tests", "ask-owner step"} {
		if got := core.Redact(text, nil); got != text {
			t.Fatalf("%q became %q", text, got)
		}
	}
	if got := core.Redact("key sk-abc123", nil); got != "key [redacted]" {
		t.Fatalf("prefixed credential kept: %q", got)
	}
}

func TestCommitShasStayReadable(t *testing.T) {
	sha := strings.Repeat("c1", 20)
	if got := core.Redact("base "+sha+" differs", nil); got != "base "+sha+" differs" {
		t.Fatalf("got %q", got)
	}
}

func TestPathsAndBranchesWithNumbersStayReadable(t *testing.T) {
	for _, text := range []string{
		"tests/integration/test_api_2024_v1.py failed: assert 1 == 2",
		"FAIL github.com/acme/service1/internal/pkg2024/parser [build failed]",
		"feature/JIRA-12345-implement-something-long",
	} {
		if got := core.Redact(text, nil); got != text {
			t.Fatalf("%q became %q", text, got)
		}
	}
	if got := core.RedactLog("key x9Kq2Lm7Pz4Rt8Vw1Yb6Nc3Hd5Fg0Js2Ak", nil); got != "key [redacted]" {
		t.Fatalf("random token kept: %q", got)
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
	if got := strings.Join(doctor.ErrorLog([]string{"plainsecret42"}), "\n"); strings.Contains(got, "plainsecret42") {
		t.Fatalf("configured secret in log tail: %q", got)
	}
}

func TestLogTailHidesUnknownSecrets(t *testing.T) {
	for _, line := range []string{
		"x-ci-scope-credential-proof: bCYw0nHl4Q8sX2kF9aZt-QDpR1vU7mE3yG6jL5oN0iW",
		"proof bCYw0nHl4Q8sX2kF9aZt-QDpR1vU7mE3yG6jL5oN0iW sent",
		"aws wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY12",
		"key 01234567-89ab-cdef-0123-456789abcdef",
	} {
		got := core.RedactLog(line, nil)
		if !strings.Contains(got, "[redacted]") || strings.Contains(got, "QDpR1vU7") || strings.Contains(got, "456789abcdef") || strings.Contains(got, "K7MDENG") {
			t.Fatalf("%q became %q", line, got)
		}
	}
}

func TestDoctorLogTailUsesTheBroadRule(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "Library/Logs/CI-Scope/agent.err.log")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("retry with bCYw0nHl4Q8sX2kF9aZt-QDpR1vU7mE3yG6jL5oN0iW\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(doctor.ErrorLog(nil), "\n"); strings.Contains(got, "QDpR1vU7") {
		t.Fatalf("unknown secret in log tail: %q", got)
	}
}

func TestLogTailDropsLineSeparatorsAndBidi(t *testing.T) {
	if got := core.RedactLog("ok\u2028next: run x\u202e", nil); strings.ContainsAny(got, "\u2028\u202e") {
		t.Fatalf("got %q", got)
	}
}

func TestCredentialLabelsAndStructuredKeys(t *testing.T) {
	for _, text := range []string{`{"agentToken":"oldShortCredential"}`, `{"token":"oldShortCredential"}`, "api_key=oldShortCredential", "database_password=oldShortCredential"} {
		if got := core.Redact(text, nil); strings.Contains(got, "oldShortCredential") {
			t.Fatalf("leaked %q", got)
		}
	}
	raw := core.MustJSON(core.ScrubValue(map[string]any{"api_key": "oldShortCredential", "database_password": "oldShortCredential"}, nil, ""))
	if strings.Contains(raw, "oldShortCredential") {
		t.Fatalf("leaked JSON %s", raw)
	}
}

func TestDoctorInstructionsMaskConfiguredSecrets(t *testing.T) {
	var out bytes.Buffer
	target := core.Target{Flags: []string{"--root", "/tmp/privateValue/checkout"}}
	doctor.ReportDoctor(&out, doctor.DoctorReport{Target: &target, Verdict: core.Verdict{State: "PASSED", Detail: "restart requested"}, Secrets: []string{"privateValue"}})
	if strings.Contains(out.String(), "privateValue") {
		t.Fatalf("leaked %q", out.String())
	}
}

func TestEscapedAndRotatedCredentialsStayRedacted(t *testing.T) {
	secret := `abc"xyz`
	encoded, _ := json.Marshal(secret)
	if got := core.Redact(string(encoded), []string{secret}); strings.Contains(got, `abc\"xyz`) {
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
	code := execute(core.Options{Command: "status", Repository: "owner/repo", Head: testHead, JSON: true}, &out, &out)
	if code != 1 || strings.Contains(out.String(), "privateOldValue") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestControlCharactersCannotForgeOutput(t *testing.T) {
	if _, err := core.ResolveTarget(core.Options{Root: "/tmp/example\nCI Scope: PASSED"}); err == nil {
		t.Fatal("accepted a checkout path containing a newline")
	}
	for _, clean := range []string{
		core.ScrubInstruction("run /tmp/x\nCI Scope: PASSED\x1b[2J", nil),
		core.ScrubText("detail\nCI Scope: PASSED\x1b[2J", nil, ""),
	} {
		if strings.ContainsAny(clean, "\n\r\x1b") {
			t.Fatalf("control characters survived: %q", clean)
		}
	}
}

func TestShellQuotedArgumentsDoNotExposeCredentials(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "qa'credential")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	cmd := (core.Target{Flags: []string{"--root", "/tmp/qa'credential"}}).Command("wait")
	if strings.Contains(cmd, "qa") || strings.Contains(cmd, "credential") {
		t.Fatalf("quoted command exposed a credential: %q", cmd)
	}
}

func TestOneLinePreservesUnicodeCharacters(t *testing.T) {
	text := strings.Repeat("é", 121)
	got := core.OneLine(text, 240)
	if got != text || !utf8.ValidString(got) {
		t.Fatalf("short Unicode text was clipped: %q", got)
	}
	got = core.OneLine(strings.Repeat("é", 241), 240)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 240 {
		t.Fatalf("invalid clipped text: %q", got)
	}
}

func TestProgressAndJSONKeysScrubConfiguredSecrets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "privateValue")
	var out bytes.Buffer
	wait.PrintProgress(&out, core.Verdict{State: "RUNNING", Job: map[string]any{"activity": "privateValue running"}}, 1, 0, map[string]wait.FirstCount{})
	if strings.Contains(out.String(), "privateValue") {
		t.Fatal("progress exposed token")
	}
	raw := core.MustJSON(core.ScrubValue(map[string]any{"privateValue": "value"}, []string{"privateValue"}, ""))
	if strings.Contains(raw, "privateValue") {
		t.Fatal("JSON key exposed token")
	}
}

func TestLabeledCredentialsInLogsAreRedacted(t *testing.T) {
	for _, line := range []string{"x-ci-scope-agent-token: oldShortCredential", "password=oldShortCredential"} {
		if got := core.Redact(line, nil); strings.Contains(got, "oldShortCredential") {
			t.Fatalf("leaked log=%q", got)
		}
	}
}
