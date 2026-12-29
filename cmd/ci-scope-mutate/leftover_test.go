// Tests of what a killed run left: the next one must not measure a mutant, and never lose an original.
package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// leave does what a run that is killed with a mutant in weak.go leaves, and gives the original.
func leave(t *testing.T, dir string) string {
	t.Helper()
	place, kept := siteIn(t, dir, 0)
	if err := kept.keep(place.file); err != nil {
		t.Fatal(err)
	}
	write(t, place.file.path, place.mutant())
	return place.file.text
}

// obey runs the command in a refusal.
func obey(t *testing.T, refusal string) string {
	t.Helper()
	_, command, _ := strings.Cut(refusal, "put the original back: ")
	command, _, _ = strings.Cut(command, " (only the rm")
	if output, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil || command == "" {
		t.Fatalf("%q in %s: %v: %s", command, refusal, err, output)
	}
	return command
}

// expectRefusal starts a run on pkg, which must change nothing in dir, and runs the command it prints: that must
// put weak.go back and let the next run start.
func expectRefusal(t *testing.T, pkg, dir, original string) {
	t.Helper()
	before := contents(t, dir)
	code, _, stderr := run(t, "--pkg", pkg, "--out", filepath.Join(t.TempDir(), "o"))
	if code != exitError || !strings.Contains(stderr, "an earlier run was stopped with a mutant in ") {
		t.Fatalf("exit %d, %s", code, stderr)
	}
	if after := contents(t, dir); !reflect.DeepEqual(before, after) {
		t.Errorf("files changed: %v", after)
	}
	command := obey(t, stderr)
	if contents(t, dir)[filepath.Join(dir, "weak.go")] != original {
		t.Errorf("not put back by %s", command)
	}
	write(t, filepath.Join(dir, "weak.go"), original+"// edited\n") // from now on an edit is no mutant
	_, _, unlock, err := open(t.Context(), dir, io.Discard)
	if err != nil {
		t.Fatalf("after %s: %v", command, err)
	}
	unlock()
	write(t, filepath.Join(dir, "weak.go"), original)
}

func TestWhatAKilledRunLeftStopsTheNextOne(t *testing.T) {
	t.Run("another package of the module", func(t *testing.T) {
		dir := weak(t)
		write(t, filepath.Join(dir, "other", "other.go"), "package other\n\nvar On = true\n")
		expectRefusal(t, filepath.Join(dir, "other"), dir, leave(t, dir))
	})
	t.Run("another letter case", leftUnderAnotherLetterCase)
	t.Run("another cache folder", func(t *testing.T) {
		dir := weak(t)
		original := leave(t, dir)
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		expectRefusal(t, dir, dir, original)
	})
	t.Run("moved", func(t *testing.T) {
		dir := weak(t)
		original := leave(t, dir)
		moved := dir + "'s" // the command must quote this
		if err := os.Rename(dir, moved); err != nil {
			t.Fatal(err)
		}
		expectRefusal(t, moved, moved, original)
	})
	t.Run("no marker", func(t *testing.T) { // git clean -fdx
		dir := weak(t)
		original := leave(t, dir)
		remove(t, filepath.Join(dir, markerName))
		expectRefusal(t, dir, dir, original)
	})
	t.Run("no marker, another name of the folder", leftUnderAnotherName)
	t.Run("half-written source", func(t *testing.T) {
		dir := weak(t)
		original := leave(t, dir)
		write(t, filepath.Join(dir, "weak.go"), "")
		expectRefusal(t, dir, dir, original)
	})
}

func leftUnderAnotherName(t *testing.T) {
	dir := weak(t)
	original, link := leave(t, dir), filepath.Join(t.TempDir(), "link")
	remove(t, filepath.Join(dir, markerName))
	if err := os.Symlink(filepath.Dir(dir), link); err != nil {
		t.Fatal(err)
	}
	again := filepath.Join(link, filepath.Base(dir))
	expectRefusal(t, again, again, original)
}

func leftUnderAnotherLetterCase(t *testing.T) {
	dir := weak(t)
	upper := filepath.Join(filepath.Dir(dir), "UPPER")
	if err := os.Rename(dir, upper); err != nil {
		t.Fatal(err)
	}
	lower := filepath.Join(filepath.Dir(dir), "upper")
	if !sameFile(upper, lower) { // a disk that tells the two apart: give the folder its second name there
		if err := os.Symlink(upper, lower); err != nil {
			t.Fatal(err)
		}
	}
	original := leave(t, upper)
	expectRefusal(t, lower, lower, original)
}

func TestTracesThatHideNoMutantEndByThemselves(t *testing.T) {
	dir := weak(t)
	_, kept := siteIn(t, dir, 0)
	if err := kept.begin(); err != nil { // killed during the unmutated run
		t.Fatal(err)
	}
	noTrace(t, kept)
	path, original := filepath.Join(dir, "weak.go"), leave(t, dir)
	write(t, path, original) // killed between two mutants, or put back by hand
	noTrace(t, kept)
}

func TestTracesThatCannotBeUsedStopTheRun(t *testing.T) {
	dir := weak(t)
	_, kept := siteIn(t, dir, 0)
	leave(t, dir)
	if err := os.RemoveAll(kept.dir); err != nil {
		t.Fatal(err)
	}
	if err := kept.check(io.Discard); err == nil || !strings.Contains(err.Error(), "is gone: "+filepath.Join(kept.dir, "weak.go")) {
		t.Errorf("no original: %v", err)
	}
	write(t, kept.marker(), "{")
	if err := kept.check(io.Discard); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("no marker: %v", err)
	}
}

func TestBeginDeletesNoOriginal(t *testing.T) {
	dir := weak(t)
	_, kept := siteIn(t, dir, 0)
	original := leave(t, dir)
	if err := kept.begin(); err != nil {
		t.Fatal(err)
	}
	if contents(t, kept.dir)[filepath.Join(kept.dir, "weak.go")] != original {
		t.Error("the original is lost")
	}
	// This marker does not name the original, so the command leaves it.
	if err := kept.check(io.Discard); err == nil || strings.Contains(obey(t, err.Error()), markerName) {
		t.Errorf("error %v", err)
	}
	noTrace(t, kept)
}

// Two killed runs with different cache folders, and git clean between them: undone from the last to the first.
func TestTwoKilledRunsAreBothUndone(t *testing.T) {
	for _, stashed := range []bool{false, true} { // whether the second mutant has gone by itself
		dir, first := weak(t), os.Getenv("XDG_CACHE_HOME")
		path := filepath.Join(dir, "weak.go")
		original := leave(t, dir)
		remove(t, filepath.Join(dir, markerName))
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		mutant := leave(t, dir)
		t.Setenv("XDG_CACHE_HOME", first)
		undone := []string{mutant, original}
		if stashed {
			write(t, path, mutant)
			undone = undone[1:]
		}
		for _, want := range undone {
			_, _, stderr := run(t, "--pkg", dir, "--out", filepath.Join(t.TempDir(), "o"))
			if command := obey(t, stderr); contents(t, dir)[path] != want {
				t.Errorf("stashed %v: not undone by %s", stashed, command)
			}
		}
		_, kept := siteIn(t, dir, 0)
		noTrace(t, kept)
	}
}

// git stash takes the mutant away and brings it back later, when nothing here knows of it any more.
func TestALeftoverThatEndsByItselfIsTold(t *testing.T) {
	for _, marked := range []bool{true, false} {
		dir := weak(t)
		_, kept := siteIn(t, dir, 0)
		empty := filepath.Join(dir, "empty")
		write(t, filepath.Join(empty, "empty.go"), "package empty\n")
		path := filepath.Join(dir, "weak.go")
		write(t, path, leave(t, dir))
		if !marked {
			remove(t, kept.marker())
		}
		for _, told := range []int{1, 0} {
			_, _, stderr := run(t, "--pkg", empty, "--out", filepath.Join(t.TempDir(), "o"))
			line := "an earlier run was killed with a mutant in " + path + "; the original is back, but a git stash"
			if strings.Count(stderr, line) != told || !strings.Contains(stderr, "nothing to change") {
				t.Errorf("marker %v: want %d notes: %s", marked, told, stderr)
			}
		}
		noTrace(t, kept)
	}
}
