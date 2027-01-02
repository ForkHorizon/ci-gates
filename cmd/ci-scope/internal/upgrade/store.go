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

// Folders in bin. A switch writes a journal with the set it puts in place, and replaced with the set that is there; then it
// replaces the files. Only when all four are in place, replaced becomes the rollback set and the journal goes.
const (
	rollbackFolder  = "rollback"
	replacedFolder  = "replaced"
	upgradeJournal  = "upgrading"
	rollbackJournal = "rolling-back"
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
	return file, nil
}

// save writes the set into a folder of bin that is not there. The folder is never seen half written.
func (s store) save(name string, set hookSet) error {
	partial := filepath.Join(s.bin, ".set.partial")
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
	if err := os.Rename(partial, filepath.Join(s.bin, name)); err != nil {
		return err
	}
	reached()
	return nil
}

// discard removes a folder of bin; it is gone in one step, as half a set could be taken for a whole one.
func (s store) discard(name string) error {
	gone := filepath.Join(s.bin, ".discarded")
	if err := os.RemoveAll(gone); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(s.bin, name), gone); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	reached()
	return os.RemoveAll(gone)
}

// switchTo puts target in place and keeps previous for a rollback. When it fails or is killed, settle ends it.
func (s store) switchTo(target, previous hookSet, journal string) error {
	if err := s.discard(replacedFolder); err != nil {
		return err
	}
	if err := s.save(journal, target); err != nil {
		return err
	}
	if err := s.save(replacedFolder, previous); err != nil {
		return err
	}
	return s.finish(target, journal)
}

func (s store) finish(target hookSet, journal string) error {
	if err := s.place(target); err != nil {
		return err
	}
	replaced := filepath.Join(s.bin, replacedFolder)
	if _, err := os.Lstat(replaced); err == nil { // else it is the rollback set already
		if err := s.discard(rollbackFolder); err != nil {
			return err
		}
		if err := os.Rename(replaced, filepath.Join(s.bin, rollbackFolder)); err != nil {
			return err
		}
		reached()
	}
	return s.discard(journal)
}

// place replaces the files one by one.
func (s store) place(target hookSet) error {
	if err := os.MkdirAll(s.hooks, 0o755); err != nil {
		return err
	}
	for _, name := range target.order(s.hooks) {
		if err := target.put(s.hooks, name); err != nil {
			return err
		}
		reached()
	}
	return nil
}

// unfinished finds the switch that was killed or failed, if the hooks are still as it left them: its journal, the set it
// puts in place and the one it replaces. Any other journal is removed: its switch replaced nothing yet, or somebody
// installed the hooks anew since.
func (s store) unfinished(current hookSet) (journal string, target, previous hookSet, err error) {
	for _, journal := range []string{rollbackJournal, upgradeJournal} {
		if _, err := os.Lstat(filepath.Join(s.bin, journal)); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		target, err := readSet(filepath.Join(s.bin, journal))
		if err != nil {
			return "", nil, nil, err
		}
		previous, err := readSet(filepath.Join(s.bin, replacedFolder))
		if err != nil {
			return "", nil, nil, err
		}
		if current.equal(target) || !current.equal(previous) && current.mixOf(target, previous) {
			return journal, target, previous, nil
		}
		if err := s.discard(journal); err != nil {
			return "", nil, nil, err
		}
	}
	return "", nil, nil, nil
}

// settle ends an unfinished switch, so that the hooks are one whole set again, and returns that set and what it did. A
// rollback is finished. An upgrade is taken back, as what it replaced is the set to keep for a rollback; only when its
// files are all in place already, or the ones before it ran no check, it is finished, and there is nothing to tell.
func (s store) settle() (hookSet, string, error) {
	current, err := readSet(s.hooks)
	if err != nil {
		return nil, "", err
	}
	journal, target, previous, err := s.unfinished(current)
	switch {
	case err != nil || journal == "":
		return current, "", err
	case journal == rollbackJournal:
		return target, "finished the rollback that was interrupted", s.finish(target, journal)
	case current.equal(target) || !previous.checks(s.hooks):
		return target, "", s.finish(target, journal)
	}
	if err := s.place(previous); err != nil {
		return nil, "", err
	}
	return previous, "took back the upgrade that was interrupted", s.discard(journal)
}

func (s store) sets() (current, saved hookSet, err error) {
	if current, err = readSet(s.hooks); err == nil {
		saved, err = readSet(filepath.Join(s.bin, rollbackFolder))
	}
	return current, saved, err
}
