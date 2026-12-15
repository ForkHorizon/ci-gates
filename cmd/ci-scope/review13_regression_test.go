// Regressions from review round 13: a --root that is not a checkout, and credential prefixes inside words.
package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestRootThatIsNotACheckoutNeverUsesTheCurrentRepository(t *testing.T) {
	cwd := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/cwdowner/cwdrepo.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", cwd}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Chdir(cwd)
	got, err := resolveTarget(options{root: t.TempDir(), head: testHead})
	if err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("target=%+v err=%v", got, err)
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
