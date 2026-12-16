// Tests redaction of tokens and long names in command output.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusKeepsLongNamesAndRedactsTokens(t *testing.T) {
	text := "FAIL internal/server/handlers_test.go:123 ForkHorizon/a-really-long-repository-name-here feature/some-very-long-branch-name-for-tests"
	if got := redact(text, nil); got != text {
		t.Fatalf("ordinary values hidden: %q", got)
	}
	for _, secret := range []string{"x9Kq2Lm7Pz4Rt8Vw1Yb6Nc3Hd5Fg0Js2Ak", "ghp_shortbutprefixed", "aGVsbG8gd29ybGQ0MTIzNDU2Nzg5MGFiY2Rl"} {
		if got := redactLog("log "+secret, nil); got != "log [redacted]" {
			t.Fatalf("token-like value kept: %q", got)
		}
	}
}

func TestNextCommandKeepsPrefixLikeNames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tg := target{repository: "acme/sk-api", head: testHead, flags: []string{"--root", "/Users/me/Basic Projects/app", "--repository", "acme/sk-api"}}
	got := scrubInstruction(tg.command("wait"), nil)
	if !strings.Contains(got, "'/Users/me/Basic Projects/app'") || !strings.Contains(got, "acme/sk-api") {
		t.Fatalf("command was rewritten: %q", got)
	}
	if got := scrubInstruction("run x --root /p/tok-abc", []string{"tok-abc"}); strings.Contains(got, "tok-abc") {
		t.Fatalf("configured secret kept: %q", got)
	}
}

func TestCredentialPrefixesOnlyAtWordStart(t *testing.T) {
	for _, text := range []string{"disk-space check failed", "flask-app tests", "ask-owner step"} {
		if got := redact(text, nil); got != text {
			t.Fatalf("%q became %q", text, got)
		}
	}
	if got := redact("key sk-abc123", nil); got != "key [redacted]" {
		t.Fatalf("prefixed credential kept: %q", got)
	}
}

func TestCommitShasStayReadable(t *testing.T) {
	sha := strings.Repeat("c1", 20)
	if got := redact("base "+sha+" differs", nil); got != "base "+sha+" differs" {
		t.Fatalf("got %q", got)
	}
}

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
