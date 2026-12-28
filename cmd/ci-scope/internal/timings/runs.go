// The local runs file: the newest runs of one repository, for `ci-scope status` and for measuring the hook.
package timings

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	maxRuns  = 50
	lockWait = 2 * time.Second // another run holds the lock for one small write; a commit must not wait for a stuck one
)

// Run is one run in the local file.
type Run struct {
	V          int     `json:"v"`
	Repository string  `json:"repository"`
	At         int64   `json:"at"` // when it started, in ms since the epoch
	Tier       string  `json:"tier"`
	Exit       int     `json:"exit"`
	State      string  `json:"state"` // of the verdict line
	Entries    []Entry `json:"entries"`
}

// Save adds a run, whose V, At and Entries it sets, to the file of its repository.
func (r *Recorder) Save(this Run, entries []Entry) error {
	this.V, this.At, this.Entries = version, r.started.UnixMilli(), entries
	path, err := runsFile(this.Repository)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lock, err := lockFile(path+".lock", lockWait)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	runs, err := readRuns(path)
	if err != nil {
		return err
	}
	runs = append(runs, this)
	text, err := json.Marshal(runs[max(0, len(runs)-maxRuns):])
	if err != nil {
		return err
	}
	return replace(path, text)
}

// runsFile is ${XDG_CACHE_HOME:-~/.cache}/ci-scope/timings/runs/<repoKey>.json. A relative cache folder is ignored, as
// the XDG rules say: it would lie in the project.
func runsFile(repository string) (string, error) {
	cache := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(cache) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		cache = filepath.Join(home, ".cache")
	}
	key := sha256.Sum256([]byte(strings.ToLower(repository)))
	return filepath.Join(cache, "ci-scope", "timings", "runs", hex.EncodeToString(key[:8])+".json"), nil
}

// readRuns starts a new list when the file is not there or is no list of runs.
func readRuns(path string) ([]Run, error) {
	text, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) { // its runs are still there: do not replace them
		return nil, err
	}
	var runs []Run
	if json.Unmarshal(text, &runs) != nil || slices.ContainsFunc(runs, func(one Run) bool { return one.V == 0 }) {
		return nil, nil
	}
	return runs, nil
}

// replace needs the lock of the file: the name of its temporary file is always the same, so a run that is killed leaves
// at most one behind.
func replace(path string, text []byte) error {
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(text)
	if err == nil {
		err = syscall.Fsync(int(file.Fd())) // File.Sync empties the disk's own cache too, which takes longer than a small check
	}
	if err = errors.Join(err, file.Close()); err == nil {
		err = os.Rename(temporary, path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temporary))
	}
	return nil
}

// lockFile takes an exclusive flock, for which it waits a limited time. It ends with the process or with Close.
func lockFile(path string, wait time.Duration) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(10 * time.Millisecond) {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file, nil
		}
		held := errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) // else waiting does not help, as on a disk without locks
		if !held || time.Now().After(deadline) {
			_ = file.Close()
			return nil, &fs.PathError{Op: "lock", Path: path, Err: err}
		}
	}
}
