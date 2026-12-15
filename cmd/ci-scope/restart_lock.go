//go:build darwin || linux || freebsd

// Coordinates agent restarts across local processes.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func lockRestart() (*os.File, string) {
	path := filepath.Join(homeDir(), "Library/Caches/CI-Scope/agent-restart.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, "could not safely coordinate an agent restart"
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, "could not safely coordinate an agent restart"
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, "another agent restart is in progress"
	}
	if err := f.Chmod(0600); err != nil {
		unlockRestart(f)
		return nil, "could not safely coordinate an agent restart"
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		unlockRestart(f)
		return nil, "could not safely coordinate an agent restart"
	}
	raw := make([]byte, 64)
	n, _ := f.ReadAt(raw, 0)
	previous, parseErr := strconv.ParseFloat(strings.TrimSpace(string(raw[:n])), 64)
	if n > 0 && recentRestart(previous, parseErr, info.ModTime()) {
		unlockRestart(f)
		return nil, "an agent restart was just requested; waiting for fresh contact"
	}
	return f, ""
}

func recentRestart(previous float64, parseErr error, modified time.Time) bool {
	at := modified
	if parseErr == nil && previous >= 1e9 && previous < 1e11 {
		at = time.Unix(0, int64(previous*1e9))
	}
	// A timestamp from a clock that was ahead must not block restarts until that date.
	since := time.Since(at)
	return since > -45*time.Second && since < 45*time.Second
}

func recordRestart(f *os.File) error {
	if f == nil {
		return fmt.Errorf("missing restart lock")
	}
	return writeLock(f, []byte(fmt.Sprintf("%.9f", float64(time.Now().UnixNano())/1e9)))
}

// writeLock overwrites in place, then trims, so a crash never leaves an empty file that reads as "no restart".
func writeLock(f *os.File, content []byte) error {
	if _, err := f.WriteAt(content, 0); err != nil {
		return err
	}
	if err := f.Truncate(int64(len(content))); err != nil {
		return err
	}
	return f.Sync()
}

func unlockRestart(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }
