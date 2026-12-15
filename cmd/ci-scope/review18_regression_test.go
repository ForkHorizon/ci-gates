// Regressions from review round 18: status keeps test names; the log tail hides unknown secrets; plain counts.
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusKeepsFailingTestNames(t *testing.T) {
	detail := "FAILED tests/test_codec.py::test_sha256_of_utf8_payload_v2_is_stable - AssertionError"
	job := map[string]any{"status": "failed", "report": map[string]any{"checks": []any{map[string]any{"id": "unit", "status": "failed", "detail": detail}}}}
	if got := strings.Join(checkLines(job, 0), "\n"); !strings.Contains(got, "test_sha256_of_utf8_payload_v2_is_stable") {
		t.Fatalf("lines=%q", got)
	}
	if got := redact("token: abc ghp_abcdef glpat-xyz xoxb-123-abc", nil); strings.Contains(got, "abc ") || strings.Contains(got, "ghp_") || strings.Contains(got, "glpat-") || strings.Contains(got, "xoxb-") {
		t.Fatalf("labelled or prefixed credential kept: %q", got)
	}
}

func TestLogTailHidesUnknownSecrets(t *testing.T) {
	for _, line := range []string{
		"x-ci-scope-credential-proof: bCYw0nHl4Q8sX2kF9aZt-QDpR1vU7mE3yG6jL5oN0iW",
		"proof bCYw0nHl4Q8sX2kF9aZt-QDpR1vU7mE3yG6jL5oN0iW sent",
		"aws wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY12",
		"key 01234567-89ab-cdef-0123-456789abcdef",
	} {
		got := redactLog(line, nil)
		if !strings.Contains(got, "[redacted]") || strings.Contains(got, "QDpR1vU7") || strings.Contains(got, "456789abcdef") || strings.Contains(got, "K7MDENG") {
			t.Fatalf("%q became %q", line, got)
		}
	}
}

func TestLargeCountsPrintAsIntegers(t *testing.T) {
	if got := counts(map[string]any{"current": 1000000.0, "total": 1234567.0}); got != "[1000000/1234567]" {
		t.Fatalf("counts=%q", got)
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
	if got := strings.Join(errorLog(nil), "\n"); strings.Contains(got, "QDpR1vU7") {
		t.Fatalf("unknown secret in log tail: %q", got)
	}
}

func TestLogTailDropsLineSeparatorsAndBidi(t *testing.T) {
	if got := redactLog("ok\u2028next: run x\u202e", nil); strings.ContainsAny(got, "\u2028\u202e") {
		t.Fatalf("got %q", got)
	}
}

func TestMalformedAgentTokenIsASetupError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", "https://127.0.0.1:1")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "test-read-token")
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "abc\n")
	var out bytes.Buffer
	code := execute(options{command: "rerun", repository: "owner/repo", head: testHead}, &out, &out)
	if code != 2 || !strings.Contains(out.String(), "no agent token") || strings.Contains(out.String(), "may have been applied") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}
