// Reading, backing up and replacing the files, with errors worded as Python words them.
package agenthooks

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"
)

// disk is what Apply does to files; a test replaces a part to fail there.
type disk struct {
	now   func() time.Time
	sync  func(*os.File) error
	write func(path, text string) error
}

var realDisk = disk{now: time.Now, sync: (*os.File).Sync, write: writeAtomic}

// readText is the file exactly as stored (CRLF stays CRLF). existed is false for a file that is not there.
func readText(path string) (text string, existed bool, err error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("cannot read %s: %w", path, systemError{err, []string{path}})
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	switch {
	case errors.Is(err, syscall.EISDIR): // Python finds the folder when it opens it, and names it
		err = systemError{err, []string{path}}
	case err != nil:
		err = systemError{err, nil}
	default:
		err = checkUTF8(data)
	}
	if err != nil {
		return "", false, fmt.Errorf("cannot read %s: %w", path, err)
	}
	return string(data), true, nil
}

// backup copies the file beside itself. The copy is created with the file's own mode, so a copy of a private file is
// never readable by others.
func (d disk) backup(path, stamp string) error {
	info, err := os.Stat(path)
	if err != nil {
		return systemError{err, []string{path}}
	}
	for n := range 100 {
		target := path + ".ci-scope-backup-" + stamp
		if n > 0 {
			target += fmt.Sprintf("-%d", n)
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode())
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return systemError{err, []string{target}}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			err = systemError{err, []string{path}}
		}
		return d.finish(out, data, err)
	}
	return fmt.Errorf("too many backups of %s in one second", path)
}

// finish writes data, flushes it to the disk and closes the file; after a failure, err included, the file is removed.
func (d disk) finish(out *os.File, data []byte, err error) error {
	if err == nil {
		if _, err = out.Write(data); err == nil {
			err = d.sync(out)
		}
		if err != nil {
			err = systemError{err, nil}
		}
	}
	if closed := out.Close(); err == nil && closed != nil {
		err = systemError{closed, nil}
	}
	if err != nil {
		return errors.Join(err, removed(out.Name()))
	}
	return nil
}

func removed(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return systemError{err, []string{path}}
	}
	return nil
}

// writeAtomic replaces the file in one step and keeps its mode; a new file is readable by all.
// Task 266 adds an atomic write to internal/upgrade: use that one instead when `ci-scope install` is wired (385/386).
func writeAtomic(path, text string) error {
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode()
	}
	folder := parent(path)
	if err := os.MkdirAll(folder, 0o777); err != nil {
		return systemError{err, []string{folder}}
	}
	out, err := os.CreateTemp(folder, "."+baseName(path)+".*.tmp")
	if err != nil {
		return systemError{err, []string{folder}}
	}
	if err := (disk{sync: (*os.File).Sync}).finish(out, []byte(text), nil); err != nil {
		return err
	}
	if err = os.Chmod(out.Name(), mode); err != nil {
		err = systemError{err, []string{out.Name()}}
	} else if err = os.Rename(out.Name(), path); err != nil {
		err = systemError{err, []string{out.Name(), path}}
	}
	if err != nil {
		return errors.Join(err, removed(out.Name()))
	}
	return nil
}

// systemError words a system error as Python's OSError does: [Errno 13] Permission denied: '/the/file'.
type systemError struct {
	err   error
	paths []string
}

func (e systemError) Unwrap() error { return e.err }

func (e systemError) Error() string {
	var number syscall.Errno
	if !errors.As(e.err, &number) {
		return e.err.Error()
	}
	reason := number.Error()
	if len(reason) > 1 && reason[1] >= 'a' && reason[1] <= 'z' { // Go made the first letter of the system's text small
		reason = strings.ToUpper(reason[:1]) + reason[1:]
	}
	text := fmt.Sprintf("[Errno %d] %s", int(number), reason)
	for i, path := range e.paths {
		text += []string{": ", " -> "}[min(i, 1)] + quoteName(path)
	}
	return text
}
