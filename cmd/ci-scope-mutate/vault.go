// Where the original of the changed file is kept while its mutant is in place, and the marker that says so.
package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// markerName is a file in the module's folder from before the unmutated run to the end: what a killed run left is
// found from the checkout itself (and, if git clean took it, from the vault), whatever its path or the cache folder is by then. The tests see it in every run,
// with the unmutated files too, and it holds no source.
const markerName = ".ci-scope-mutate-run"

const ownerSuffix = ".owner"

// vault keeps originals outside the checkout: beside the source file the tests could see the copy (a test that lists
// its folder), and git add could take it.
type vault struct{ root, dir, id string } // id: of this run, random

// newVault is ${XDG_CACHE_HOME:-~/.cache}/ci-scope/mutate/<device>-<inode of the module's folder>.
func newVault(root string) (vault, error) {
	cache := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(cache) { // the XDG rules ignore a relative one
		home, err := os.UserHomeDir()
		if err != nil {
			return vault{}, err
		}
		cache = filepath.Join(home, ".cache")
	}
	var found syscall.Stat_t
	if err := syscall.Stat(root, &found); err != nil {
		return vault{}, err
	}
	return vault{root, filepath.Join(cache, "ci-scope", "mutate", fmt.Sprintf("%x-%x", found.Dev, found.Ino)), rand.Text()}, nil
}

func (v vault) marker() string { return filepath.Join(v.root, markerName) }

// begin marks the checkout, with no file changed yet. It deletes nothing: that is for check, which looks first.
func (v vault) begin() error { return v.mark(marker{Vault: v.dir, ID: v.id}) }

func (v vault) mark(now marker) error {
	text, err := json.Marshal(now)
	if err != nil {
		return err
	}
	return replace(v.marker(), string(text)+"\n")
}

// keep saves the original, then marks the file: from then on a stopped run can be undone.
func (v vault) keep(file *source) error {
	saved := filepath.Join(v.dir, file.name)
	if err := os.MkdirAll(filepath.Dir(saved), 0o700); err != nil {
		return err
	}
	text, err := json.Marshal(owner{v.root, v.id})
	if err != nil {
		return err
	}
	if err := replace(v.dir+ownerSuffix, string(text)+"\n"); err != nil {
		return err
	}
	if err := replace(saved, file.text); err != nil {
		return err
	}
	return v.mark(marker{v.dir, file.name, hash(file.text), v.id})
}

// forget ends what keep began, once the file is the original again: a later edit must not look like a mutant.
func (v vault) forget() error {
	if err := v.begin(); err != nil {
		return err
	}
	return drop(v.dir)
}

// restore puts the original back in place of the mutant. Whoever else changed the file meanwhile, also back to the
// original, ends the run: the tests did not see just the mutant. free makes room when the disk is full, which may be the
// mutant's doing.
func (v vault) restore(file *source, mutant string, written bool, free func()) error {
	path := file.path
	help := advice(filepath.Join(v.dir, file.name), path, v.marker())
	edited := fmt.Errorf("%s was edited while a mutant was in it, it holds the edit and maybe the mutant; %s", path, help)
	now, err := os.ReadFile(path)
	switch {
	case err != nil:
		return fmt.Errorf("%s cannot be read: %w; %s", path, err, help)
	case string(now) == file.text && !written:
		return v.forget()
	case string(now) == file.text:
		return errors.Join(fmt.Errorf("%s was put back by something else while a mutant was in it: this run says nothing", path),
			v.forget())
	case strings.HasPrefix(mutant, string(now)): // the mutant, or the part of it that was written
		err := writeOriginal(path, file.text, os.O_CREATE|os.O_TRUNC)
		if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
			free() // takes a while: look again
			now, err = os.ReadFile(path)
			if err == nil && !strings.HasPrefix(mutant, string(now)) && !strings.HasPrefix(file.text, string(now)) {
				return edited
			}
			if err == nil {
				err = writeOriginal(path, file.text, os.O_CREATE|os.O_TRUNC)
			}
		}
		if err != nil {
			return fmt.Errorf("%s still holds a mutant: %w; %s", path, err, help)
		}
		return v.forget()
	}
	return edited
}

// replace writes a file in one step: a half-written one must never look like the whole. The .tmp is always a new file:
// one that is there may be a link that came with the sources.
func replace(path, text string) error {
	if err := os.Remove(path + ".tmp"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := writeSynced(path+".tmp", text, os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return errors.Join(err, os.Remove(path+".tmp"))
	}
	return nil
}

// writeOriginal is where a test makes the disk full.
var writeOriginal = writeSynced

// writeSynced returns when the text is on the disk: the original may be the only good copy.
func writeSynced(path, text string, how int) error {
	file, err := os.OpenFile(path, os.O_WRONLY|how, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}
