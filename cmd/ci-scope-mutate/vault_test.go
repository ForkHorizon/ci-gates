// Tests that the file is always put back or its original kept, whatever ends a run.
package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTheFileIsPutBackHoweverTheTestsEnd(t *testing.T) {
	t.Parallel()
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	before := contents(t, dir)
	saved := filepath.Join(kept.dir, "weak.go")
	inPlace := func() {
		if now := contents(t, dir); len(now) != len(before)+1 || now[place.file.path] != place.mutant() ||
			now[kept.marker()] != `{"Vault":"`+kept.dir+`","File":"weak.go","Hash":"`+hash(place.file.text)+`","ID":"`+kept.id+`"}`+"\n" {
			t.Errorf("not just the mutant and the marker: %v", now)
		}
		if contents(t, kept.dir)[saved] != place.file.text {
			t.Error("the original is not kept")
		}
		for path, mode := range map[string]os.FileMode{kept.dir: 0o700, saved: 0o600} {
			if found, err := os.Stat(path); err != nil || found.Mode().Perm() != mode {
				t.Errorf("%s: %v, %v", path, found, err)
			}
		}
	}
	for name, test := range map[string]tester{
		"result": func(context.Context, string) (outcome, error) { inPlace(); return outcome{}, nil },
		"error":  func(context.Context, string) (outcome, error) { inPlace(); return outcome{}, errors.New("broken") },
		"panic":  func(context.Context, string) (outcome, error) { inPlace(); panic("broken") },
	} {
		func() {
			defer func() {
				if caught := recover(); (caught != nil) != (name == "panic") {
					t.Errorf("%s: recovered %v", name, caught)
				}
			}()
			if _, err := (campaign{kept: kept, test: test}).try(t.Context(), place); (err != nil) != (name == "error") {
				t.Errorf("%s: error %v", name, err)
			}
		}()
		noTrace(t, kept)
		if after := contents(t, dir); !reflect.DeepEqual(before, after) {
			t.Errorf("%s: files changed: %v", name, after)
		}
	}
}

// noTrace: the next run may start, and then neither the marker nor the originals are left.
func noTrace(t *testing.T, kept vault) {
	t.Helper()
	if err := kept.check(io.Discard); err != nil {
		t.Error(err)
	}
	for _, path := range []string{kept.dir, kept.dir + ownerSuffix, kept.marker()} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left: %v", path, err)
		}
	}
}

func TestAnEditDuringTheRunIsNotOverwritten(t *testing.T) {
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	const edit = "package weak // edited\n"
	// While a mutant is in place: both versions stay, and the next run does not start on them.
	during := func(context.Context, string) (outcome, error) { write(t, place.file.path, edit); return outcome{}, nil }
	saved := filepath.Join(kept.dir, "weak.go")
	_, err := campaign{kept: kept, test: during}.try(t.Context(), place)
	if err == nil || !strings.Contains(err.Error(), place.file.path+" was edited") || !strings.Contains(err.Error(), saved) {
		t.Errorf("error %v", err)
	}
	if contents(t, dir)[place.file.path] != edit || contents(t, kept.dir)[saved] != place.file.text {
		t.Error("a version is lost")
	}
	if err := kept.check(io.Discard); err == nil {
		t.Error("the next run would start")
	}
	// Between two mutants: nothing is written.
	never := func(context.Context, string) (outcome, error) { t.Error("tested"); return outcome{}, nil }
	if _, err = (campaign{kept: kept, test: never}).try(t.Context(), place); err == nil || !strings.Contains(err.Error(), "changed during the run") {
		t.Errorf("error %v", err)
	}
	if contents(t, dir)[place.file.path] != edit {
		t.Error("the edit is lost")
	}
}

// Saving the original takes some milliseconds, in which an editor may save the file.
func TestAnEditWhileTheOriginalIsSavedIsNotOverwritten(t *testing.T) {
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	const edit = "package weak // edited\n"
	afterKeep = func() { write(t, place.file.path, edit) }
	defer func() { afterKeep = func() {} }()
	never := func(context.Context, string) (outcome, error) { t.Error("tested"); return outcome{}, nil }
	var out bytes.Buffer
	total, err := campaign{kept, never, &out, &bytes.Buffer{}}.run(t.Context(), []site{place})
	if err == nil || !strings.Contains(err.Error(), "changed during the run") || total != (totals{}) || out.Len() > 0 {
		t.Errorf("%v, %+v, %s", err, total, out.String())
	}
	if contents(t, dir)[place.file.path] != edit {
		t.Error("the edit is lost")
	}
	noTrace(t, kept)
}

// git checkout during the run: the tests may have seen the original, so the mutant has no result.
func TestAFilePutBackMeanwhileEndsTheRunWithoutAResult(t *testing.T) {
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	putBack := func(context.Context, string) (outcome, error) {
		write(t, place.file.path, place.file.text)
		return outcome{}, nil
	}
	var out bytes.Buffer
	total, err := campaign{kept, putBack, &out, &bytes.Buffer{}}.run(t.Context(), []site{place})
	if err == nil || !strings.Contains(err.Error(), "was put back by something else") || total.valid != 0 || out.Len() != 0 {
		t.Errorf("%+v, %v, %s", total, err, out.String())
	}
	noTrace(t, kept)
}

func TestARestoreKnowsWhatIsInTheFile(t *testing.T) {
	file := &source{path: filepath.Join(t.TempDir(), "f.go"), name: "f.go", text: "original"}
	for now, written := range map[string]bool{"original": false, "a mutant": true, "a mu": false, "": false} {
		write(t, file.path, now)
		kept := vault{t.TempDir(), filepath.Join(t.TempDir(), "kept"), "id"}
		if err := errors.Join(kept.keep(file), kept.restore(file, "a mutant", written, func() {})); err != nil {
			t.Errorf("%q: %v", now, err)
		}
		if _, err := os.Stat(kept.dir); !errors.Is(err, os.ErrNotExist) { // else a later edit looks like a mutant
			t.Errorf("%q: the saved original is left: %v", now, err)
		}
		if text := contents(t, filepath.Dir(file.path))[file.path]; text != "original" {
			t.Errorf("%q became %q", now, text)
		}
	}
}

// Without a saved original no mutant may go in, and a place that was not tried has no verdict.
func TestAnOriginalThatCannotBeSavedEndsTheRun(t *testing.T) {
	for name, block := range map[string]func(kept vault) string{ // a folder where a file must go, or the reverse
		"folder":           func(kept vault) string { return filepath.Join(kept.dir, "weak.go", "in") },
		"unfinished file":  func(kept vault) string { return filepath.Join(kept.dir, "weak.go.tmp", "in") },
		"cache":            func(kept vault) string { return kept.dir },
		"unfinished mark":  func(kept vault) string { return filepath.Join(kept.marker()+".tmp", "in") },
		"mark of the file": func(kept vault) string { return filepath.Join(kept.marker(), "in") },
	} {
		dir := weak(t)
		place, kept := siteIn(t, dir, 0)
		write(t, block(kept), "")
		before := contents(t, dir)
		var out, progress bytes.Buffer
		never := func(context.Context, string) (outcome, error) { t.Errorf("%s: tested", name); return outcome{}, nil }
		total, err := campaign{kept, never, &out, &progress}.run(t.Context(), []site{place})
		if err == nil || total != (totals{}) || out.Len()+progress.Len() > 0 {
			t.Errorf("%s: %v, %+v, %s%s", name, err, total, out.String(), progress.String())
		}
		if after := contents(t, dir); !reflect.DeepEqual(before, after) {
			t.Errorf("%s: files changed: %v", name, after)
		}
	}
}

func TestAMutantThatCannotBeTakenOutIsReported(t *testing.T) {
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	locks := func(context.Context, string) (outcome, error) { return outcome{}, os.Chmod(place.file.path, 0o444) }
	var out bytes.Buffer
	total, err := campaign{kept, locks, &out, &bytes.Buffer{}}.run(t.Context(), []site{place})
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "still holds a mutant") || total != (totals{}) || out.Len() > 0 {
		t.Errorf("%v, %+v, %s", err, total, out.String())
	}
	if err := os.Chmod(place.file.path, 0o644); err != nil {
		t.Fatal(err)
	}
	expectRefusal(t, dir, dir, place.file.text)
}

func TestAReadOnlySourceEndsTheRunAndLeavesNothing(t *testing.T) {
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	if err := os.Chmod(place.file.path, 0o444); err != nil {
		t.Fatal(err)
	}
	_, err := campaign{kept: kept}.try(t.Context(), place)
	if !errors.Is(err, os.ErrPermission) || strings.Contains(err.Error(), "mutant") {
		t.Errorf("error %v", err)
	}
	noTrace(t, kept)
}

func TestAFailedRestoreOrOutputEndsTheRun(t *testing.T) {
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	closed, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	survived := func(context.Context, string) (outcome, error) { return outcome{}, nil }
	if _, err := (campaign{kept, survived, closed, &bytes.Buffer{}}).run(t.Context(), []site{place}); !errors.Is(err, os.ErrClosed) {
		t.Errorf("output: error %v", err)
	}
	lost := func(context.Context, string) (outcome, error) { return outcome{}, os.Remove(place.file.path) }
	if _, err := (campaign{kept, lost, &bytes.Buffer{}, &bytes.Buffer{}}).run(t.Context(), []site{place}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("restore: error %v", err)
	}
}
