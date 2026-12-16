// Tests how the ci-scope target is found.
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaitTimeoutBoundsGitDiscovery(t *testing.T) {
	dir := t.TempDir()
	git := filepath.Join(dir, "git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\nexec /bin/sleep 5\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", "https://example.com")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "test-read-token")
	var out, errOut bytes.Buffer
	start := time.Now()
	code := runCommand([]string{"wait", "--timeout", "0.1", "--json"}, &out, &errOut)
	if code != 2 || time.Since(start) > 2*time.Second || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "timed out while reading the checkout") {
		t.Fatalf("exit=%d elapsed=%v output=%q", code, time.Since(start), out.String())
	}
}
