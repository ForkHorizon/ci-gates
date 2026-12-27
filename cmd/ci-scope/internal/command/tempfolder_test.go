// The temporary folder of a run. That a stop removes it too is tested in package run.
package command

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTempFolderIsAbsoluteAndGoneAfterRemove(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TMPDIR", ".") // the commands of a check run in another folder
	path, remove, err := TempFolder("ci-scope-test-")
	if err != nil || !filepath.IsAbs(path) {
		t.Fatalf("%q, error %v", path, err)
	}
	if err := os.WriteFile(filepath.Join(path, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	remove()
	if _, err := os.Stat(path); !os.IsNotExist(err) || folders.paths[path] {
		t.Errorf("still there: %v, known: %v", err, folders.paths[path])
	}
	t.Setenv("TMPDIR", "missing")
	if _, _, err := TempFolder("x"); err == nil {
		t.Error("no error without a place for it")
	}
}
