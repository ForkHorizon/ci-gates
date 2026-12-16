// Tests redaction of tokens and long names in command output.
package main

import (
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
