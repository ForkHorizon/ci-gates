// How the Python run path starts the Go gates: nothing in the caller's environment may change their answer.
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// guardExit runs scripts/test_guard.py on an edit of the file and gives its exit code.
func guardExit(t *testing.T, folder, file string, env ...string) int {
	t.Helper()
	script, err := filepath.Abs("../../scripts/test_guard.py")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("python3", script)
	command.Dir, command.Env = folder, append(os.Environ(), append([]string{"CI_SCOPE_ALLOW_TEST_EDIT="}, env...)...)
	command.Stdin = strings.NewReader(`{"tool_input": {"file_path": "` + file + `"}}`)
	output, err := command.CombinedOutput()
	var failed *exec.ExitError
	if err != nil && !errors.As(err, &failed) {
		t.Fatalf("%v: %s", err, output)
	}
	return command.ProcessState.ExitCode()
}

func TestTheCallersEnvironmentDoesNotChangeAGate(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "test_a.py"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "test_a.py"}} {
		if output, err := exec.Command("git", append([]string{"-C", folder}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	settings := filepath.Join(t.TempDir(), "goenv")
	if err := os.WriteFile(settings, []byte("GOFLAGS=-n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"A=", "GOFLAGS=-n", "GOENV=" + settings, "GOWORK=" + folder + "/go.work", "GO111MODULE=off", "GOOS=plan9", "GOARCH=386", "CI_SCOPE_INSTALL_CHECK=1"} {
		if code := guardExit(t, folder, "test_a.py", env); code != 2 {
			t.Errorf("%s: a tracked test may be edited: exit %d", env, code)
		}
		if code := guardExit(t, folder, "app.py", env); code != 0 {
			t.Errorf("%s: another file is refused: exit %d", env, code)
		}
	}
}

func TestAGoThatFailsDoesNotBlockEdits(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\nexit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := guardExit(t, t.TempDir(), "test_a.py", "PATH="+bin+":"+os.Getenv("PATH")); code != 0 {
		t.Errorf("exit %d", code)
	}
}
