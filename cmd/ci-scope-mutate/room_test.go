// Tests that the original is put back on a full disk too, and never over an edit.
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A mutant can make a test fill the disk, and go is killed before it frees anything.
func TestTheWorkMakesRoomForTheOriginal(t *testing.T) {
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	var full string
	writes := 0
	writeOriginal = func(path, text string, how int) error {
		writes++
		if exists(full) {
			return errors.Join(writeSynced(path, text[:len(text)/2], how), syscall.ENOSPC)
		}
		return writeSynced(path, text, how)
	}
	defer func() { writeOriginal = writeSynced }()
	fills := func(_ context.Context, work string) (outcome, error) { full = work; return outcome{passed: 1}, nil }
	found, err := campaign{kept: kept, test: fills}.try(t.Context(), place)
	if err != nil || found.passed != 1 || writes != 2 {
		t.Errorf("%+v, %v, %d writes", found, err, writes)
	}
	if contents(t, dir)[place.file.path] != place.file.text {
		t.Error("the original is not back")
	}
	noTrace(t, kept)
}

// fullDisk is one way the first write of the original can fail.
type fullDisk struct {
	failure error
	half    int                     // how much of the original the failed write leaves; -1: the mutant is still there
	during  func(path string) error // while room is made
	frees   int
	message string // of the error; none: the original is back
}

// Making room can take seconds, in which an editor may save the file.
func TestTheSecondWriteLooksAgain(t *testing.T) {
	defer func() { writeOriginal = writeSynced }()
	remains := func(string) error { return nil }
	for name, test := range map[string]fullDisk{
		"full":           {syscall.ENOSPC, 20, remains, 1, ""},
		"over the quota": {syscall.EDQUOT, 20, remains, 1, ""},
		"empty":          {syscall.ENOSPC, 0, remains, 1, ""},
		"still a mutant": {syscall.ENOSPC, -1, remains, 1, ""},
		"edited": {syscall.ENOSPC, 20, func(path string) error { return os.WriteFile(path, []byte("an edit"), 0o600) }, 1,
			"was edited while a mutant was in it"},
		"gone":        {syscall.ENOSPC, 20, os.Remove, 1, "still holds a mutant"},
		"not allowed": {syscall.EACCES, -1, remains, 0, "still holds a mutant"},
	} {
		test.restore(t, name)
	}
}

func (test fullDisk) restore(t *testing.T, name string) {
	dir := weak(t)
	place, kept := siteIn(t, dir, 0)
	path, original := place.file.path, place.file.text
	if err := kept.keep(place.file); err != nil {
		t.Fatal(err)
	}
	write(t, path, place.mutant())
	writes, frees, left := 0, 0, ""
	writeOriginal = func(path, text string, how int) error {
		if writes++; writes > 1 {
			return writeSynced(path, text, how)
		}
		if test.half >= 0 {
			write(t, path, text[:test.half])
		}
		return test.failure
	}
	err := kept.restore(place.file, place.mutant(), true, func() {
		frees++
		if err := test.during(path); err != nil {
			t.Error(err)
		}
		left = contents(t, dir)[path]
	})
	if frees != test.frees {
		t.Errorf("%s: room made %d times", name, frees)
	}
	if test.message == "" {
		if err != nil || contents(t, dir)[path] != original {
			t.Errorf("%s: not restored: %v", name, err)
		}
		noTrace(t, kept)
		return
	}
	if err == nil || !strings.Contains(err.Error(), test.message) || writes != 1 {
		t.Errorf("%s: %v, %d writes", name, err, writes)
	}
	if frees > 0 && contents(t, dir)[path] != left {
		t.Errorf("%s: the file was changed", name)
	}
	if contents(t, kept.dir)[filepath.Join(kept.dir, "weak.go")] != original || !exists(kept.marker()) {
		t.Errorf("%s: the original or the marker is gone", name)
	}
}
