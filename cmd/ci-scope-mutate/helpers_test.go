// What the tests share: copies of testdata/weak, whole runs in this process, and this binary as the tool itself.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const asTool = "CI_SCOPE_MUTATE_AS_TOOL"

// TestMain lets a test start this binary as the tool itself, to send it real signals.
func TestMain(m *testing.M) {
	if os.Getenv(asTool) != "" {
		main()
	}
	cache, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "ci-scope-mutate-cache")
	if err != nil {
		panic(err)
	}
	if cache, err = filepath.Abs(cache); err != nil { // a relative XDG_CACHE_HOME is ignored: that would be the real one
		panic(err)
	}
	// GOTMPDIR: some tests kill go, or the tool before it can remove anything.
	if err := errors.Join(os.Setenv("XDG_CACHE_HOME", cache), os.Setenv("GOTMPDIR", cache)); err != nil {
		panic(err)
	}
	code := m.Run()
	if err := os.RemoveAll(cache); err != nil {
		panic(err)
	}
	os.Exit(code)
}

// weak copies the weak package into a module of its own: the repository's files are never changed by a test.
func weak(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/weak")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "go.mod"), "module example.com/weak\n\ngo 1.26\n")
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// contents is every file under dir by path.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := execute(t.Context(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func rows(t *testing.T, path string) []row {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var found []row
	for line := range strings.Lines(string(data)) {
		var one row
		if err := json.Unmarshal([]byte(line), &one); err != nil {
			t.Fatal(err)
		}
		found = append(found, one)
	}
	return found
}

// siteIn gives one site of the weak package in dir, and where its original is kept.
func siteIn(t *testing.T, dir string, index int) (site, vault) {
	t.Helper()
	_, opened, unlock, err := open(t.Context(), dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	sites, err := findSites(opened.files, opened.packages)
	if err != nil {
		t.Fatal(err)
	}
	return sites[index], opened.kept
}

// scratch is a package with one function and the given test file, in a module of its own.
func scratch(t *testing.T, code, test string) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/scratch\n\ngo 1.26\n")
	write(t, filepath.Join(dir, "scratch.go"), "package main\n\n"+code)
	write(t, filepath.Join(dir, "scratch_test.go"), "package main\n\n"+test)
	return dir
}

func expectSummary(t *testing.T, dir, want string) []row {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	code, stdout, stderr := run(t, "--pkg", dir, "--out", out)
	if code != 0 || stdout != dir+": "+want+"\n" {
		t.Errorf("exit %d, got %q, want %q: %s", code, stdout, want, stderr)
	}
	return rows(t, out)
}
