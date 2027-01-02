// The command line reaches `ci-scope upgrade`.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeIsACommand(t *testing.T) {
	t.Setenv("CI_SCOPE_INSTALL_CHECK", "")
	path := filepath.Join(t.TempDir(), "out")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	code := run([]string{"upgrade", "--help"}, out, out)
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(path); code != 0 || err != nil || !strings.HasPrefix(string(text), "usage: ci-scope upgrade ") {
		t.Errorf("exit %d, %v: %s", code, err, text)
	}
}
