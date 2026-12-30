// Tests that the binary knows the check command.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckIsDispatchedWithItsArguments(t *testing.T) {
	t.Setenv("CI_SCOPE_INSTALL_CHECK", "")
	for _, row := range []struct {
		args        []string
		code        int
		out, errOut string
	}{
		{[]string{"check", "--tier", "nope"}, 2, "", "ci-scope check: error: argument --tier: invalid choice: 'nope'"},
		{[]string{"check", "--event", "pull_request"}, 2, "CI Scope: FAILED — --event pull_request needs --base and --head\n", ""},
		{[]string{"--help"}, 0, "usage: ci-scope {check|status|wait|rerun|cancel|doctor|hook} [flags]\n", ""},
		{nil, 2, "CI Scope: ERROR — usage: ci-scope {check|status|wait|rerun|cancel|doctor} [flags]\n", ""},
	} {
		out, errOut := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "err")
		code := run(row.args, create(t, out), create(t, errOut))
		if gotOut, gotErr := read(t, out), read(t, errOut); code != row.code || !strings.HasPrefix(gotOut, row.out) || !strings.Contains(gotErr, row.errOut) || row.errOut == "" && gotErr != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", row.args, code, gotOut, gotErr)
		}
	}
}

func create(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
