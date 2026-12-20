//go:build darwin || linux || freebsd

// Stores the checks one agent session started: ~/.cache/ci-scope/sessions/<session id>.json, locked and atomic.
package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// sessionTarget is one pushed commit a session waits for.
type sessionTarget struct {
	RepositoryRoot string `json:"repositoryRoot"`
	Repository     string `json:"repository"`
	Head           string `json:"head"`
	PushedAt       int64  `json:"pushedAt"`
	Blocks         int    `json:"blocks"`
	Shown          string `json:"shown,omitempty"`      // marker name of an owner request shown with no marker written
	Background     bool   `json:"background,omitempty"` // pushed in the background: may land after the hook ran
	Branch         string `json:"branch,omitempty"`     // local branch pushed (the one the push named, else HEAD's); "" detached
	// BackgroundOutput is the client's output file of the background command that pushed (Claude Code's Bash
	// timeout): the push may still be running until the client appends its exit line.
	BackgroundOutput string `json:"backgroundOutput,omitempty"`
	// Previous is the target this one replaced: back in place if this head turns out not to be on the remote
	// (a failed push of a newer commit must not erase the check still running for the older one).
	Previous *sessionTarget `json:"previous,omitempty"`
}

var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,199}$`)

const sessionMaxAge = 7 * 24 * time.Hour

// sessionLockWait bounds waiting for another hook's write; the Stop hook waits less (stopLockWait) to keep its budget.
const sessionLockWait = 5 * time.Second

func sessionsDir() string { return filepath.Join(core.HomeDir(), ".cache/ci-scope/sessions") }

// readSession returns the session's targets without locking; a missing or corrupt file has none.
func readSession(id string) []sessionTarget {
	if !sessionIDPattern.MatchString(id) {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(sessionsDir(), id+".json"))
	if err != nil {
		return nil
	}
	var stored []sessionTarget
	if json.Unmarshal(raw, &stored) != nil {
		return nil
	}
	valid := []sessionTarget{}
	for _, t := range stored {
		if validTarget(t) {
			trimPrevious(&t)
			valid = append(valid, t)
		}
	}
	return valid
}

// maxPrevious bounds the chain of replaced targets (each failed push in a row adds one).
const maxPrevious = 8

// trimPrevious cuts the chain of replaced targets at the first invalid one, and after maxPrevious.
func trimPrevious(t *sessionTarget) {
	for depth := 0; t.Previous != nil; depth++ {
		if depth == maxPrevious || !validTarget(*t.Previous) {
			t.Previous = nil
			return
		}
		t = t.Previous
	}
}

func validTarget(t sessionTarget) bool {
	return filepath.IsAbs(t.RepositoryRoot) && core.RepositoryPattern.MatchString(t.Repository) && core.HeadPattern.MatchString(t.Head) && t.Blocks >= 0
}

// updateSession applies change to the session's targets under an exclusive lock and writes the result atomically.
func updateSession(id string, change func([]sessionTarget) []sessionTarget) error {
	return updateSessionWithin(id, sessionLockWait, change)
}

func updateSessionWithin(id string, wait time.Duration, change func([]sessionTarget) []sessionTarget) error {
	if !sessionIDPattern.MatchString(id) {
		return errors.New("invalid session id")
	}
	dir := sessionsDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// ponytail: one lock for every session's file, so the 7-day prune never races another session's write;
	// per-session locks if many sessions ever contend (each write holds it for one small fsync).
	lock, err := lockFile(filepath.Join(dir, ".lock"), wait)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	pruneSessions(dir)
	targets := change(readSession(id))
	if len(targets) == 0 {
		if err := os.Remove(filepath.Join(dir, id+".json")); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return writeAtomic(filepath.Join(dir, id+".json"), []byte(core.MustJSON(targets)))
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(tmp.Name()); err != nil && !os.IsNotExist(err) {
			return
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// lockFile takes an exclusive flock, retrying for up to wait; the lock goes with the process if it dies.
func lockFile(path string, wait time.Duration) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			// Touched so the 7-day prune never deletes a lock that is in use.
			now := time.Now()
			if err := os.Chtimes(path, now, now); err != nil {
				_ = f.Close()
				return nil, err
			}
			return f, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// pruneSessions deletes session, lock and leftover temporary files not touched for 7 days.
func pruneSessions(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-sessionMaxAge)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			continue
		}
	}
}

func sameRepository(a, b string) bool { return strings.EqualFold(a, b) }

// sameTarget: one check per (repository, branch); two branches of one repository are tracked side by side.
func sameTarget(a, b sessionTarget) bool {
	return sameRepository(a.Repository, b.Repository) && a.Branch == b.Branch
}

// targetKey names a (repository, branch) in file names: 16 hex of sha256 of the lowercase owner/name, "\n", branch.
func targetKey(st sessionTarget) string {
	sum := sha256.Sum256([]byte(strings.ToLower(st.Repository) + "\n" + st.Branch))
	return hex.EncodeToString(sum[:])[:16]
}
