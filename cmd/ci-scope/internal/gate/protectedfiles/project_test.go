// Throwaway projects for the tests of the gate.
package protectedfiles

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The caller's git setup, such as a hook's GIT_* variables or an ignore file, must not reach the tests.
func TestMain(m *testing.M) {
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "XDG_CONFIG_HOME": os.DevNull,
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		_ = os.Setenv(name, value)
	}
	os.Exit(m.Run())
}

// entry is what lies at a path: one of the four, or nothing for a nil entry.
type entry struct {
	Text       *string
	Raw        []byte // no UTF-8, so base64 in the JSON
	Link       string
	Repository bool
}

// project is a folder of a test.
type project struct {
	*testing.T
	root string
}

func (p project) git(args ...string) {
	p.Helper()
	if output, err := exec.Command("git", append([]string{"-C", p.root}, args...)...).CombinedOutput(); err != nil {
		p.Fatalf("git %q: %v\n%s", args, err, output)
	}
}

func (p project) put(files map[string]*entry) {
	p.Helper()
	for _, name := range slices.Sorted(maps.Keys(files)) { // a file goes before the folder in its place comes
		if err := p.putOne(filepath.Join(p.root, name), files[name]); err != nil {
			p.Fatal(err)
		}
	}
}

func (p project) putOne(path string, file *entry) error {
	if info, err := os.Lstat(path); err == nil && !info.IsDir() {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if file == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	switch {
	case file.Link != "":
		return os.Symlink(file.Link, path)
	case file.Repository:
		p.git("init", "-q", path)
		p.git("-C", path, "commit", "-q", "--allow-empty", "-m", "c")
		return nil
	case file.Text != nil:
		return os.WriteFile(path, []byte(*file.Text), 0o600)
	}
	return os.WriteFile(path, file.Raw, 0o600)
}
