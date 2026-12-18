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

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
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

func TestExplicitRepositoryRequiresVerifiableOrigin(t *testing.T) {
	dir := t.TempDir()
	if _, err := core.Git(dir, "init"); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Git(dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := core.ResolveTarget(core.Options{Root: dir, Repository: "owner/other"}); err == nil {
		t.Fatal("unverified repository accepted")
	}
}

func TestTargetExpandsHomeAndAcceptsOriginAlias(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "checkout")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init"}, {"remote", "add", "origin", "https://git.company.test/Owner/Repo.git"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "test"},
	} {
		if _, err := core.Git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	got, err := core.ResolveTarget(core.Options{Root: "~/checkout"})
	canonical, canonicalErr := filepath.EvalSymlinks(dir)
	if err != nil || canonicalErr != nil || got.Root != canonical || got.Repository != "Owner/Repo" {
		t.Fatalf("target=%#v error=%v", got, err)
	}
}

func TestSSHRemoteAliasAndJSONSetupError(t *testing.T) {
	if got := core.RepositoryFromRemote("git@github-work:owner/repo.git"); got != "owner/repo" {
		t.Fatalf("repo=%q", got)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", "")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "")
	var out bytes.Buffer
	code := execute(core.Options{Command: "status", JSON: true}, &out, &out)
	if code != 2 || !json.Valid(out.Bytes()) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}
