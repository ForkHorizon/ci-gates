// Tests that no go command leaves its work folder, however it ends.
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// private gives this test an empty folder for all temporary files that are made from now on.
func private(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("GOTMPDIR", "")
	return dir
}

func expectEmpty(t *testing.T, dir string) {
	t.Helper()
	if left, err := os.ReadDir(dir); err != nil || len(left) > 0 {
		t.Errorf("left in %s: %v, %v", dir, left, err)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// scriptedGo puts a shell script in place of go.
func scriptedGo(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "go")
	write(t, path, "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(path)+":"+os.Getenv("PATH"))
	return path
}

// What a test left running may write to the folder until stopRun has ended it.
func TestTheWorkGoesAfterTheLastProcess(t *testing.T) {
	dir := weak(t)
	scriptedGo(t, `(i=0; while [ $i -lt 3000 ]; do i=$((i+1)); mkdir -p "$GOTMPDIR/late"; done) > /dev/null 2>&1 &
sleep 0.2; exit 1`)
	tmp := private(t)
	if found, err := goTest(t.Context(), dir, time.Minute); err == nil {
		t.Errorf("%+v", found)
	}
	time.Sleep(100 * time.Millisecond)
	expectEmpty(t, tmp)
}

func TestGoGetsAWorkFolderAndTheNamesOfItsRuns(t *testing.T) {
	dir, outer := weak(t), t.TempDir()
	seen := scriptedGo(t, `[ -d "$GOTMPDIR" ] && env > "$0.env"; exit 1`) + ".env"
	t.Setenv("GOTMPDIR", outer) // the user's, or that of the run this one is inside of
	t.Setenv(runNames, "outer")
	for name, start := range map[string]func() error{
		"test": func() error { _, err := goTest(t.Context(), dir, time.Minute); return err },
		"list": func() error { _, _, err := list(t.Context(), dir); return err },
	} {
		if err := start(); err == nil {
			t.Errorf("%s: no error", name)
		}
		values := map[string]string{}
		for line := range strings.Lines(contents(t, filepath.Dir(seen))[seen]) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			values[key] = value
		}
		if !strings.HasPrefix(values["GOTMPDIR"], outer+"/mutate-") {
			t.Errorf("%s: GOTMPDIR %q", name, values["GOTMPDIR"])
		}
		if names := values[runNames]; name == "test" && (!strings.HasPrefix(names, "outer/") || len(names) < 20) {
			t.Errorf("%s: %s %q", name, runNames, names)
		}
		expectEmpty(t, outer)
		remove(t, seen)
		// Without a folder go is not started.
		t.Setenv("GOTMPDIR", filepath.Join(outer, "missing"))
		if err := start(); !errors.Is(err, os.ErrNotExist) || exists(seen) {
			t.Errorf("%s: %v", name, err)
		}
		t.Setenv("GOTMPDIR", outer)
	}
}

func TestWorkThatCannotBeRemovedChangesNoVerdict(t *testing.T) {
	dir, tmp := weak(t), private(t)
	write(t, filepath.Join(dir, "lock_test.go"), `package weak

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLock(t *testing.T) {
	locked := filepath.Join(os.Getenv("GOTMPDIR"), "locked")
	if err := os.MkdirAll(filepath.Join(locked, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
}
`)
	t.Cleanup(func() { // else nobody can remove it, wherever a broken tool has made it
		for _, place := range []string{dir, tmp, filepath.Join(tmp, "*")} {
			locked, _ := filepath.Glob(filepath.Join(place, "locked"))
			for _, path := range locked {
				if err := os.Chmod(path, 0o755); err != nil {
					t.Error(err)
				}
			}
		}
	})
	found, err := goTest(t.Context(), dir, time.Minute)
	if err != nil || len(found.failed) > 0 || found.passed == 0 {
		t.Errorf("%+v, %v", found, err)
	}
	if locked, err := filepath.Glob(filepath.Join(tmp, "*", "locked")); err != nil || len(locked) != 1 {
		t.Errorf("nothing was locked: %v, %v", locked, err)
	}
}

// go runs in the package's folder, and the user's folder may be named from another one.
func TestARelativeWorkFolderIsTheUsers(t *testing.T) {
	for _, name := range []string{"GOTMPDIR", "TMPDIR"} {
		t.Run(name, func(t *testing.T) {
			dir, here := weak(t), private(t)
			if err := os.Mkdir(filepath.Join(here, "tmp"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Chdir(here)
			t.Setenv(name, "tmp")
			if found, err := goTest(t.Context(), dir, time.Minute); err != nil || found.passed == 0 {
				t.Errorf("%+v, %v", found, err)
			}
			if _, _, err := list(t.Context(), dir); err != nil {
				t.Error(err)
			}
			expectEmpty(t, filepath.Join(here, "tmp"))
		})
	}
}

// go env -w saves it in a file only go reads. The environment comes first, as for go.
func TestTheSavedWorkFolderIsUsed(t *testing.T) {
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	dir, saved, given := weak(t), t.TempDir(), t.TempDir()
	settings := filepath.Join(t.TempDir(), "env")
	write(t, settings, "GOTMPDIR="+saved+"\n")
	calls := scriptedGo(t, `echo "$1 $GOTMPDIR" >> "$0.calls"; exec '`+realGo+`' "$@"`) + ".calls"
	tmp := private(t)
	t.Setenv("GOENV", settings)
	for want, set := range map[string]string{saved: "", given: given} {
		t.Setenv("GOTMPDIR", set)
		if code, _, stderr := run(t, "--pkg", dir, "--out", filepath.Join(t.TempDir(), "o"), "--count", "2"); code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		var asked, used int
		for line := range strings.Lines(contents(t, filepath.Dir(calls))[calls]) {
			if line == "env \n" {
				asked++
			} else if strings.Contains(line, " "+want+"/mutate-") {
				used++
			} else {
				t.Errorf("GOTMPDIR %q: %s", set, line)
			}
		}
		if asked != 0 && set != "" || asked != 1 && set == "" || used != 4 { // list, the unmutated run and two mutants
			t.Errorf("GOTMPDIR %q: asked %d times, used %d times", set, asked, used)
		}
		remove(t, calls)
		expectEmpty(t, want)
		expectEmpty(t, tmp)
	}
}

func TestWhyGoDoesNotAnswerIsTold(t *testing.T) {
	dir := weak(t)
	private(t)
	for script, want := range map[string]string{"echo no such toolchain >&2; exit 1": "no such toolchain", "exit 1": "exit status 1"} {
		scriptedGo(t, script)
		code, _, stderr := run(t, "--pkg", dir, "--out", filepath.Join(t.TempDir(), "o"))
		if code != exitError || !strings.Contains(stderr, "go env GOTMPDIR: "+want) {
			t.Errorf("exit %d, %s", code, stderr)
		}
	}
}
