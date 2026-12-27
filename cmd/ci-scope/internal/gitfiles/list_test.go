// The list of git and the names of the disk.
package gitfiles

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestListHasTrackedAndNewFiles(t *testing.T) { // not parallel: the developer's own ignored files must not count
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "XDG_CONFIG_HOME": os.DevNull} {
		t.Setenv(name, value)
	}
	root := t.TempDir()
	git(t, root, "init", "-q")
	for name, text := range map[string]string{".gitignore": "*.log\n", "a b\n.go": "", "é.go": "", "kept.log": "", "dropped.log": ""} {
		write(t, root, name, text)
	}
	git(t, root, "add", "-f", "kept.log")
	want := []string{".gitignore", "a b\n.go", "kept.log", "é.go"}
	listed, err := List(t.Context(), root)
	if got := slices.Sorted(slices.Values(splitNames(listed))); err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q and error %v, want %q", got, err, want)
	}
	if got, err := Listed(t.Context(), root, nil); err != nil || len(got) != len(want) {
		t.Errorf("without a list: %q and error %v", got, err)
	}
	if got, err := Listed(t.Context(), t.TempDir(), want[:1]); err != nil || !slices.Equal(got, want[:1]) {
		t.Errorf("the given list: %q and error %v", got, err)
	}
	if _, err := List(t.Context(), t.TempDir()); err == nil || !strings.HasPrefix(err.Error(), "cannot list the files of the repository: ") {
		t.Errorf("outside a repository: error %v", err)
	}
}

// link gives a file more names.
func link(t *testing.T, root, name string, more ...string) {
	t.Helper()
	for _, other := range more {
		if err := os.Link(filepath.Join(root, name), filepath.Join(root, other)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOneNameOfEachFileIsLeft(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "Src"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, root, "Src/Foo.ts", "")
	write(t, root, "Src/cafe\u0301.ts", "")
	link(t, root, "Src/Foo.ts", "Src/AAA.ts", "Src/zzz.ts")                           // another name of the same file is another file here
	if err := os.Symlink("gone.ts", filepath.Join(root, "Src/Link.ts")); err != nil { // the name of a link is its own
		t.Fatal(err)
	}
	spelled := DiskSpelling(root)
	for _, name := range []string{"Src/Foo.ts", "Src/AAA.ts", "Src/zzz.ts", "gone/A.ts", "Src/gone.ts", "gone"} {
		if got := spelled(name); got != name {
			t.Errorf("%s is spelled %s", name, got)
		}
	}
	_, err := os.Stat(filepath.Join(root, "src/foo.ts"))
	strict := err != nil // this disk tells upper and lower case apart: every name stays as it is
	for name, want := range map[string]string{
		"SRC/foo.ts": "Src/Foo.ts", "src/zzz.TS": "Src/zzz.ts", "src/gone.ts": "Src/gone.ts", "src": "Src",
		"src/link.ts":      "Src/Link.ts",
		"src/caf\u00e9.ts": "Src/cafe\u0301.ts",
	} {
		if strict {
			want = name
		}
		if got := spelled(name); got != want {
			t.Errorf("%s is spelled %q, want %q", name, got, want)
		}
	}
	for _, test := range [][2]string{
		{"src/foo.ts SRC/Foo.ts Src/Foo.ts src/foo.ts", "Src/Foo.ts"},
		{"SRC/Foo.ts src/foo.ts", "src/foo.ts"},
		{"src/foo.ts SRC/Foo.ts", "src/foo.ts"},
		{"gone/a.ts gone/A.ts", "gone/A.ts gone/a.ts"},
		{"src/AAA.ts src/Foo.ts", "src/AAA.ts src/Foo.ts"},
	} {
		names, want := strings.Fields(test[0]), strings.Fields(test[1])
		if strict {
			want = slices.Compact(slices.Sorted(slices.Values(names)))
		}
		if got := OnePerFile(names, spelled); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", names, got, want)
		}
	}
}

// TestHardLinksAreNotMixedUp: with several entries for one file nothing tells which of them a composed name is.
func TestHardLinksAreNotMixedUp(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const composed, decomposed = "caf\u00e9.ts", "cafe\u0301.ts"
	write(t, root, decomposed, "")
	link(t, root, decomposed, "aaa.ts", "zzz.ts")
	listed := []string{"aaa.ts", composed, "zzz.ts"}
	if got := OnePerFile(listed, DiskSpelling(root)); !slices.Equal(got, listed) {
		t.Errorf("got %q, want %q", got, listed)
	}
}

func TestGitThatFailsWithoutAWord(t *testing.T) { // changes PATH, so not parallel
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "git"), []byte("#!/bin/sh\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder)
	if _, err := List(t.Context(), folder); err == nil || err.Error() != "cannot list the files of the repository: git ls-files exited with 3" {
		t.Errorf("List: error %v", err)
	}
	if _, err := Git(t.Context(), folder, "status"); err == nil || err.Error() != "git command failed" {
		t.Errorf("Git: error %v", err)
	}
}
