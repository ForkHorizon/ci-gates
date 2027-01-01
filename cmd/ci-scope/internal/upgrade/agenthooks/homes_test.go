// Whole homes: files, modes, stdout, stderr and exit code are those of Python's installer (testdata/homes, written once
// by scripts/install_hooks.py with its git hook part left out).
package agenthooks

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// entry is a file, a folder or a link. {BASE} in a text stands for the temporary folder; a file that may not be read
// has neither text nor base64.
type entry struct {
	Path, Mode, Text, Link string
	Base64                 []byte
	Dir                    bool
}

type goldenHome struct {
	About, Home string
	Env         map[string]string
	Files       []entry
	Steps       []struct {
		HooksDir       string
		Uninstall      bool
		Code           int
		Stdout, Stderr string
		Changed        []entry // what is new or different after the step; the installer never deletes
	}
}

func TestMain(m *testing.M) {
	syscall.Umask(0o022) // the one the golden modes were written under
	os.Exit(m.Run())
}

// tempFolder has no link in its path, as the paths in messages have none.
func tempFolder(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	t.Cleanup(func() { // a folder that may not be written could not be deleted
		check(t, filepath.WalkDir(base, func(path string, item fs.DirEntry, err error) error {
			if err == nil && item.IsDir() {
				err = os.Chmod(path, 0o755)
			}
			return err
		}))
	})
	return base
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (e entry) content(base string) string {
	if e.Base64 != nil {
		return string(e.Base64)
	}
	return strings.ReplaceAll(e.Text, "{BASE}", base)
}

func (e entry) mode(t *testing.T) fs.FileMode {
	t.Helper()
	mode, err := strconv.ParseUint(e.Mode, 8, 32)
	check(t, err)
	return fs.FileMode(mode)
}

func create(t *testing.T, base string, files []entry) {
	t.Helper()
	for _, file := range files {
		path := filepath.Join(base, file.Path)
		switch {
		case file.Link != "":
			check(t, os.Symlink(strings.ReplaceAll(file.Link, "{BASE}", base), path))
		case file.Dir:
			check(t, os.MkdirAll(path, 0o755))
		default:
			check(t, os.WriteFile(path, []byte(file.content(base)), 0o644))
		}
	}
	for _, file := range files {
		if file.Link == "" {
			check(t, os.Chmod(filepath.Join(base, file.Path), file.mode(t)))
		}
	}
}

// snapshot describes everything below base, one text per path: kind, mode and content.
func snapshot(t *testing.T, base string) map[string]string {
	t.Helper()
	found := map[string]string{}
	check(t, filepath.WalkDir(base, func(path string, item fs.DirEntry, err error) error {
		if err != nil || path == base {
			return err
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		text := info.Mode().Perm().String()
		switch {
		case item.Type() == fs.ModeSymlink:
			text, err = os.Readlink(path)
			text = "link " + text
		case item.IsDir():
			text = "dir " + text
		case info.Mode().Perm()&0o400 != 0:
			var data []byte
			data, err = os.ReadFile(path)
			text += "\n" + string(data)
		}
		found[strings.TrimPrefix(path, base+"/")] = text
		return err
	}))
	return found
}

// want is the snapshot text of a golden entry.
func (e entry) want(t *testing.T, base string) string {
	t.Helper()
	switch {
	case e.Link != "":
		return "link " + strings.ReplaceAll(e.Link, "{BASE}", base)
	case e.Dir:
		return "dir " + e.mode(t).String()
	case e.mode(t)&0o400 == 0:
		return e.mode(t).String()
	}
	return e.mode(t).String() + "\n" + e.content(base)
}

func compare(t *testing.T, got, want map[string]string) {
	t.Helper()
	for path, text := range want {
		if got[path] != text {
			t.Errorf("%s is\n%q, want\n%q", path, got[path], text)
		}
	}
	for path, text := range got {
		if _, known := want[path]; !known {
			t.Errorf("%s was written: %q", path, text)
		}
	}
}

func TestHomes(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("testdata/homes/*.json")
	check(t, err)
	if len(files) != 67 {
		t.Fatalf("%d golden homes, want 67", len(files))
	}
	for _, file := range files {
		t.Run(strings.TrimSuffix(filepath.Base(file), ".json"), func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(file)
			check(t, err)
			var golden goldenHome
			check(t, json.Unmarshal(data, &golden))
			golden.replay(t)
		})
	}
}

func (g goldenHome) replay(t *testing.T) {
	t.Helper()
	base := tempFolder(t)
	put := func(text string) string { return strings.ReplaceAll(text, "{BASE}", base) }
	create(t, base, g.Files)
	want := snapshot(t, base)
	for i, step := range g.Steps {
		options := Options{
			Home: filepath.Join(base, g.Home), Dir: base, Uninstall: step.Uninstall,
			Getenv: func(name string) string { return put(g.Env[name]) },
			now:    func() time.Time { return time.Date(2027, 1, 1, 0, 0, i+1, 0, time.Local) },
		}
		if step.HooksDir != "" {
			options.CLI = put(step.HooksDir) + "/ci-scope"
		}
		var stdout, stderr strings.Builder
		code := Run(options, "install_hooks", &stdout, &stderr)
		if code != step.Code || stdout.String() != put(step.Stdout) || stderr.String() != put(step.Stderr) {
			t.Errorf("step %d: exit %d\n%s%s\nwant exit %d\n%s%s", i+1, code, &stdout, &stderr, step.Code, put(step.Stdout), put(step.Stderr))
		}
		want = maps.Clone(want)
		for _, file := range step.Changed {
			want[file.Path] = file.want(t, base)
		}
		compare(t, snapshot(t, base), want)
	}
}
