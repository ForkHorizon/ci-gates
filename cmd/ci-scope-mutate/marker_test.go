// Tests that a marker or an original of another checkout is never used, and nothing is written elsewhere.
package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Two disks can have the same device and inode, one after the other.
func TestTheOriginalsOfAnotherDiskStay(t *testing.T) {
	first, second := weak(t), weak(t)
	_, from := siteIn(t, first, 0)
	_, kept := siteIn(t, second, 0)
	original := leave(t, first)
	if err := errors.Join(os.Rename(from.dir, kept.dir), os.Rename(from.dir+ownerSuffix, kept.dir+ownerSuffix)); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"package weak // another project\n", original} {
		for _, marked := range []bool{false, true} {
			write(t, filepath.Join(second, "weak.go"), text)
			if marked {
				if err := kept.begin(); err != nil {
					t.Fatal(err)
				}
			}
			before := contents(t, second)
			err := kept.check(io.Discard)
			if err == nil || strings.Contains(err.Error(), "cp ") || !strings.Contains(err.Error(), first) {
				t.Errorf("error %v", err)
			}
			if !reflect.DeepEqual(before, contents(t, second)) || contents(t, kept.dir)[filepath.Join(kept.dir, "weak.go")] != original {
				t.Error("a file is changed or lost")
			}
		}
	}
	// An original nobody is named for is not taken for this checkout's either.
	remove(t, kept.marker())
	for _, nobody := range []string{"", "{}"} {
		write(t, kept.dir+ownerSuffix, nobody)
		if err := kept.check(io.Discard); err == nil || strings.Contains(err.Error(), "cp ") {
			t.Errorf("error %v", err)
		}
	}
}

// The sources may bring a link with the name of a file the tool writes.
func TestALinkInPlaceOfATemporaryFileIsNotFollowed(t *testing.T) {
	dir, victim := weak(t), filepath.Join(t.TempDir(), "victim")
	write(t, victim, "precious")
	place, kept := siteIn(t, dir, 0)
	if err := os.MkdirAll(kept.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{kept.marker(), kept.dir + ownerSuffix, filepath.Join(kept.dir, "weak.go")} {
		if err := os.Symlink(victim, path+".tmp"); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(kept.keep(place.file), kept.restore(place.file, place.mutant(), false, func() {})); err != nil {
		t.Error(err)
	}
	if contents(t, filepath.Dir(victim))[victim] != "precious" {
		t.Error("the link was followed")
	}
	noTrace(t, kept)
}

// It only names the folder: nothing is written to it.
func TestTheUsualFolderIsBelowTheHomeFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, cache := range []string{"", "relative"} {
		t.Setenv("XDG_CACHE_HOME", cache)
		kept, err := newVault(weak(t))
		if err != nil || filepath.Dir(kept.dir) != filepath.Join(home, ".cache", "ci-scope", "mutate") {
			t.Errorf("%q: %+v, %v", cache, kept, err)
		}
	}
}

// expectNoCommand: the marker is of no use, so nothing is changed and no command is offered.
func expectNoCommand(t *testing.T, kept vault) {
	t.Helper()
	before := contents(t, kept.root)
	err := kept.check(io.Discard)
	if err == nil || !strings.Contains(err.Error(), "belongs to another run") || strings.Contains(err.Error(), "cp ") ||
		!strings.HasSuffix(err.Error(), "then delete only "+kept.marker()) { // not the original, which it names too
		t.Errorf("error %v", err)
	}
	if after := contents(t, kept.root); !reflect.DeepEqual(before, after) {
		t.Errorf("files changed: %v", after)
	}
}

// A copy of a checkout names the originals of the first one, which may still need them and may have saved newer ones.
func TestACopyOfACheckoutDoesNotTouchTheOriginalsOfTheFirst(t *testing.T) {
	first, second := weak(t), weak(t)
	_, kept := siteIn(t, second, 0)
	original := leave(t, first)
	for path, text := range contents(t, first) { // cp -R
		write(t, filepath.Join(second, filepath.Base(path)), text)
	}
	expectNoCommand(t, kept)
	expectRefusal(t, first, first, original)
}

func TestAMarkerIsOnlyGoodForTheOriginalItWasWrittenFor(t *testing.T) {
	dir := weak(t)
	_, kept := siteIn(t, dir, 0)
	leave(t, dir)
	saved := filepath.Join(kept.dir, "weak.go")
	write(t, saved, "package weak // of another run\n")
	expectNoCommand(t, kept)
	if contents(t, kept.dir)[saved] == "" {
		t.Error("the other original is lost")
	}
}

// A marker can come with the sources: it must not make the tool offer a command that writes elsewhere.
func TestAMarkerThatNamesOtherFoldersIsRefused(t *testing.T) {
	dir := weak(t)
	_, kept := siteIn(t, dir, 0)
	inside := filepath.Join(dir, "v", "w")
	for _, crafted := range []marker{
		{Vault: kept.dir, File: "../victim"},
		{Vault: kept.dir, File: "/victim"},
		{Vault: inside, File: "victim"},
		{Vault: "x/ci-scope/mutate/" + filepath.Base(kept.dir), File: "victim"},
		{Vault: kept.dir + "/../../../ci-scope/mutate/" + filepath.Base(kept.dir), File: "victim"},
	} {
		crafted.Hash = hash("evil")
		if filepath.IsAbs(crafted.Vault) {
			write(t, filepath.Join(crafted.Vault, crafted.File), "evil")
		}
		if err := kept.mark(crafted); err != nil {
			t.Fatal(err)
		}
		expectNoCommand(t, kept)
	}
}
