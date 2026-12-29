// What an earlier run left: the originals it saved and the marker that names them, checked before anything is changed.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// owner is kept beside a folder of originals, from before the first is saved until the last is gone: another disk can
// have the same device and inode.
type owner struct{ Root, ID string }

// marker is what the marker file holds: which file has a mutant, as a path below the module's folder and below Vault,
// where its original is, and the hash of that original. No file: no mutant is in place.
type marker struct{ Vault, File, Hash, ID string }

// check refuses to start while a file differs from its saved original, with or without the marker: git clean takes that
// away and leaves the mutant. The file may have been edited since, so a person decides. Originals that their files
// equal are obsolete; they go, and notes says so: whatever took the mutant away may bring it back. Those of another
// checkout stay.
func (v vault) check(notes io.Writer) error {
	left, err := v.left()
	if err != nil {
		return err
	}
	folders := []string{v.dir}
	if left.File != "" && left.Vault != v.dir { // the cache was elsewhere: the last run is undone first
		folders = []string{left.Vault, v.dir}
	}
	for _, folder := range folders {
		names, err := originals(folder)
		if err != nil {
			return err
		}
		if err := v.owns(folder, left.ID); err != nil && len(names) > 0 {
			return err
		}
		for _, name := range names {
			saved, path := filepath.Join(folder, name), filepath.Join(v.root, name)
			original, err := os.ReadFile(saved)
			if now, unread := os.ReadFile(path); err != nil || unread != nil || string(now) != string(original) {
				named := ""
				if left.Vault == folder && left.File == name { // else it is still needed for the original it names
					named = v.marker()
				}
				return fmt.Errorf("an earlier run was stopped with a mutant in %s; %s", path, advice(saved, path, named))
			}
			_, _ = fmt.Fprintf(notes, "ci-scope-mutate: an earlier run was killed with a mutant in %s; the original is back, "+
				"but a git stash or another copy may still hold the mutant\n", path)
		}
		if err := drop(folder); err != nil {
			return err
		}
		if err := os.Remove(v.marker()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// owns: the originals in folder were saved by the run that wrote the marker, or else in this checkout.
func (v vault) owns(folder, id string) error {
	text, err := os.ReadFile(folder + ownerSuffix)
	var saved owner
	if err == nil {
		err = json.Unmarshal(text, &saved)
	}
	if err == nil && (id != "" && saved.ID == id || sameFile(saved.Root, v.root)) {
		return nil
	}
	return fmt.Errorf("the originals in %s were saved by a run in %q, not in %s; look for a mutant there (here, if it was "+
		"moved) with git diff, and delete them only when it needs none of them", folder, saved.Root, v.root)
}

// drop deletes a folder of originals. What says whose they are goes last.
func drop(folder string) error {
	if err := os.RemoveAll(folder); err != nil {
		return err
	}
	return os.RemoveAll(folder + ownerSuffix)
}

// left reads the marker, if there is one. It may be a copy from another checkout or come with the sources: only an
// original of this folder is used, and only the one the marker was written for.
func (v vault) left() (marker, error) {
	unusable := func(why string) (marker, error) {
		return marker{}, fmt.Errorf("an earlier run was stopped and %s %s; look for a mutant with git diff, then delete only %[1]s",
			v.marker(), why)
	}
	text, err := os.ReadFile(v.marker())
	if errors.Is(err, fs.ErrNotExist) {
		return marker{}, nil
	}
	if err != nil {
		return marker{}, err
	}
	var left marker
	if err := json.Unmarshal(text, &left); err != nil || left.Vault == "" {
		return unusable("cannot be read")
	}
	if left.File == "" {
		return left, nil
	}
	// The cache may have been elsewhere, but the folder's own name in it is the same.
	own := filepath.IsAbs(left.Vault) && filepath.Clean(left.Vault) == left.Vault &&
		strings.HasSuffix(left.Vault, filepath.Join("/ci-scope/mutate", filepath.Base(v.dir)))
	if !own || !filepath.IsLocal(left.File) {
		return unusable(fmt.Sprintf("names %q in %q, which belongs to another run or checkout", left.File, left.Vault))
	}
	original, err := os.ReadFile(filepath.Join(left.Vault, left.File))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return unusable(fmt.Sprintf("names an original that is gone: %s", filepath.Join(left.Vault, left.File)))
	case err != nil:
		return marker{}, err
	case hash(string(original)) != left.Hash:
		return unusable(fmt.Sprintf("names %q in %q, but what is there now belongs to another run", left.File, left.Vault))
	}
	return left, nil
}

func hash(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

// originals lists the files saved in folder. A .tmp was never finished, and then no mutant was written.
func originals(folder string) ([]string, error) {
	var names []string
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.HasSuffix(path, ".tmp") {
			return err
		}
		name, err := filepath.Rel(folder, path)
		names = append(names, name)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return names, err
}

// advice is the command that puts the original back. The saved one goes too: later edits must not look like a mutant.
func advice(saved, path, marker string) string {
	done := quote(saved)
	if marker != "" {
		done += " " + quote(marker)
	}
	return fmt.Sprintf("put the original back: cp %s %s && rm -f %s (only the rm if the file is right as it is)",
		quote(saved), quote(path), done)
}

func quote(path string) string { return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'" }
