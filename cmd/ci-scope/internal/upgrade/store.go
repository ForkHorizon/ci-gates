// The switch from one set of hook files to another, and what is done about one that was killed.
package upgrade

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Folders in bin. The two journals hold the set that is being put in place, from before the first file is replaced until
// after the last one; rollback then holds the set that was there.
const (
	rollbackFolder   = "rollback"
	upgradeJournal   = "upgrading"
	rollbackJournal  = "rolling-back"
	replacedRollback = "rollback.old"
)

// reached is called after every change on the disk; a test kills the process there.
var reached = func() {}

// store is the folder ~/.ci-scope/bin and the hooks folder it delivers to.
type store struct{ bin, hooks string }

// lock lets one upgrade or rollback run at a time. The system frees it when the process ends, however it ends.
func (s store) lock() (*os.File, error) {
	if err := os.MkdirAll(s.bin, 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(s.bin, ".lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("another ci-scope upgrade is running: %w", err), file.Close())
	}
	return file, s.repair()
}

// repair undoes half a replacement of the rollback folder.
func (s store) repair() error {
	old, current := filepath.Join(s.bin, replacedRollback), filepath.Join(s.bin, rollbackFolder)
	if _, err := os.Lstat(current); errors.Is(err, fs.ErrNotExist) {
		if err := os.Rename(old, current); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.RemoveAll(old)
}

// save writes the set into a folder of bin. The folder is never seen half written.
func (s store) save(name string, set hookSet) error {
	partial, folder, old := filepath.Join(s.bin, ".set.partial"), filepath.Join(s.bin, name), filepath.Join(s.bin, replacedRollback)
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	if err := os.Mkdir(partial, 0o755); err != nil {
		return err
	}
	for _, file := range fileNames {
		if err := set.put(partial, file); err != nil {
			return err
		}
	}
	if name == rollbackFolder {
		if err := os.Rename(folder, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		reached()
	}
	if err := os.Rename(partial, folder); err != nil {
		return err
	}
	reached()
	return os.RemoveAll(old)
}

// discard removes a journal; it is gone in one step, as half a journal could be taken for a whole one.
func (s store) discard(names ...string) error {
	gone := filepath.Join(s.bin, ".journal.old")
	for _, name := range names {
		if err := os.RemoveAll(gone); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(s.bin, name), gone); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		reached()
	}
	return os.RemoveAll(gone)
}

// switchTo puts target in place and keeps previous for a rollback.
func (s store) switchTo(target, previous hookSet, journal string) error {
	if err := s.save(journal, target); err != nil {
		return err
	}
	if err := s.save(rollbackFolder, previous); err != nil {
		return err
	}
	return s.place(target)
}

// place replaces the files one by one; both journals are done then.
func (s store) place(target hookSet) error {
	if err := os.MkdirAll(s.hooks, 0o755); err != nil {
		return err
	}
	for _, name := range target.order() {
		if err := target.put(s.hooks, name); err != nil {
			return err
		}
		reached()
	}
	return s.discard(upgradeJournal, rollbackJournal)
}

// interrupted finds the switch that was killed, if the hooks are still as it left them: its journal and that set. Any
// other journal is removed: its switch replaced nothing yet, or somebody installed the hooks anew since.
func (s store) interrupted(current, saved hookSet) (string, hookSet, error) {
	for _, journal := range []string{rollbackJournal, upgradeJournal} {
		folder := filepath.Join(s.bin, journal)
		if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		target, err := readSet(folder)
		if err != nil {
			return "", nil, err
		}
		// A complete upgrade is no longer interrupted; a complete rollback is, or a second one would roll forward again.
		if current.mixOf(target, saved) && (journal == rollbackJournal || !current.equal(target)) {
			return journal, target, nil
		}
		if err := s.discard(journal); err != nil {
			return "", nil, err
		}
	}
	return "", nil, nil
}

// settle ends a killed switch before an upgrade, so that the hooks are one whole set again, and returns that set. A killed
// rollback is finished. A killed upgrade is taken back: the set from before it is the one to keep for a rollback.
func (s store) settle() (hookSet, error) {
	current, saved, err := s.sets()
	if err != nil {
		return nil, err
	}
	journal, target, err := s.interrupted(current, saved)
	if err != nil || journal == "" {
		return current, err
	}
	if journal == upgradeJournal && saved.checks(s.hooks) {
		target = saved
	}
	return target, s.place(target)
}

func (s store) sets() (current, saved hookSet, err error) {
	if current, err = readSet(s.hooks); err == nil {
		saved, err = readSet(filepath.Join(s.bin, rollbackFolder))
	}
	return current, saved, err
}
