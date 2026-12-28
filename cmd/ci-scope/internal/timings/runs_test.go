// Tests the local runs file: its place, its size, and what happens when it is broken or two runs end at once.
package timings

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	writer     = "CI_SCOPE_TIMINGS_WRITER"
	repository = "ForkHorizon/Example"
	// printf forkhorizon/example | shasum -a 256 | cut -c1-16
	key = "c71b7f62bf4251e0"
)

func TestMain(m *testing.M) {
	if name := os.Getenv(writer); name != "" { // one of two processes that write at once
		for range 20 {
			if err := save(name); err != nil {
				_, _ = os.Stderr.WriteString(err.Error())
				os.Exit(1)
			}
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func save(tier string) error {
	r := New(func() time.Time { return time.UnixMilli(1234567) })
	return r.Save(Run{Repository: repository, Tier: tier, Exit: 1, State: "FAILED"}, r.Finish())
}

// cache is a new cache folder and the runs file in it.
func cache(t *testing.T) (folder, file string) {
	t.Helper()
	folder = filepath.Join(t.TempDir(), "cache")
	t.Setenv("XDG_CACHE_HOME", folder)
	return folder, filepath.Join(folder, "ci-scope/timings/runs", key+".json")
}

func saved(t *testing.T, file string) (runs []Run) {
	t.Helper()
	text, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(text, &runs)
	}
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestTheFirstRunMakesTheFile(t *testing.T) {
	folder, file := cache(t)
	if err := save("commit"); err != nil {
		t.Fatal(err)
	}
	const want = `[{"v":1,"repository":"ForkHorizon/Example","at":1234567,"tier":"commit","exit":1,"state":"FAILED",` +
		`"entries":[{"series":"run","name":"total","status":"ok","startMs":0,"durationMs":0}]}]`
	if text, err := os.ReadFile(file); err != nil || string(text) != want {
		t.Errorf("error %v, %s", err, text)
	}
	files := 0
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o600)
		if entry.IsDir() {
			mode = 0o700
		} else {
			files++
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s has the mode %s", path, info.Mode())
		}
		return nil
	})
	if err != nil || files != 2 { // the list and its lock; no temporary file is left
		t.Errorf("%d files, error %v", files, err)
	}
}

func TestTheOldestRunGoes(t *testing.T) {
	_, file := cache(t)
	for at := range maxRuns + 1 {
		if at == maxRuns && len(saved(t, file)) != maxRuns {
			t.Error("a run went too early")
		}
		if err := save(strings.Repeat("x", at)); err != nil {
			t.Fatal(err)
		}
	}
	runs := saved(t, file)
	if len(runs) != 50 || runs[0].Tier != "x" || len(runs[49].Tier) != 50 {
		t.Errorf("%d runs, the first %q, the last %q", len(runs), runs[0].Tier, runs[len(runs)-1].Tier)
	}
}

func TestABrokenFileIsReplaced(t *testing.T) {
	_, file := cache(t)
	for _, broken := range []string{"", "[{", `{"v":1}`, `[1]`, "null", `[null]`, `[{"x":1}]`, `[{"v":1}] x`} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := save("commit"); err != nil || len(saved(t, file)) != 1 {
			t.Errorf("%q: error %v, %d runs", broken, err, len(saved(t, file)))
		}
	}
}

func TestAFileThatCannotBeReadIsKept(t *testing.T) {
	_, file := cache(t)
	if err := save("commit"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o200); err != nil {
		t.Fatal(err)
	}
	err := save("push")
	if chmod := os.Chmod(file, 0o600); chmod != nil {
		t.Fatal(chmod)
	}
	if runs := saved(t, file); err == nil || len(runs) != 1 || runs[0].Tier != "commit" {
		t.Errorf("error %v, runs %+v", err, runs)
	}
}

func TestAFailedWriteLeavesNoTemporaryFile(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	if err := replace(folder, []byte("[]")); err == nil { // a file cannot take the place of a folder
		t.Fatal("no error")
	}
	if _, err := os.Stat(folder + ".tmp"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the temporary file: %v", err)
	}
}

func TestWhatAKilledRunLeftDoesNotHarm(t *testing.T) {
	_, file := cache(t)
	if err := save("one"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file+".tmp", []byte(strings.Repeat("[", 9000)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := save("two"); err != nil || len(saved(t, file)) != 2 {
		t.Errorf("error %v, runs %+v", err, saved(t, file))
	}
}

func TestALinkIsNotFollowed(t *testing.T) {
	_, file := cache(t)
	if err := save("one"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{file + ".tmp", file + ".lock"} {
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.RemoveAll(name); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, name); err != nil {
			t.Fatal(err)
		}
		if err := save("two"); err == nil {
			t.Errorf("%s: no error", name)
		}
		if _, err := os.Stat(victim); err == nil {
			t.Errorf("%s: written through the link", name)
		}
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestALockThatCannotBeTakenIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "pipe") // it has no locks, as some network disks
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := lockFile(path, 20*time.Second); err == nil || time.Since(started) > 10*time.Second {
		t.Errorf("error %v after %s", err, time.Since(started))
	}
}

func TestTwoProcessesWriteAtOnce(t *testing.T) {
	_, file := cache(t)
	var running []*exec.Cmd
	for _, name := range []string{"one", "two"} {
		process := exec.Command(os.Args[0])
		process.Env = append(os.Environ(), writer+"="+name)
		process.Stderr = os.Stderr
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		running = append(running, process)
	}
	for _, process := range running {
		if err := process.Wait(); err != nil {
			t.Error(err)
		}
	}
	landed := map[string]int{}
	for _, run := range saved(t, file) {
		landed[run.Tier]++
	}
	if landed["one"] != 20 || landed["two"] != 20 {
		t.Errorf("landed %v", landed)
	}
}

func TestAHeldLockIsWaitedForButNotForEver(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "lock")
	first, err := lockFile(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockFile(path, 30*time.Millisecond); err == nil {
		t.Fatal("two runs hold the lock")
	}
	time.AfterFunc(50*time.Millisecond, func() { _ = first.Close() })
	second, err := lockFile(path, 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Close()
}

func TestWhereTheFileLies(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for set, want := range map[string]string{"/some/cache": "/some/cache", "": home + "/.cache", "relative": home + "/.cache"} {
		t.Setenv("XDG_CACHE_HOME", set)
		for _, name := range []string{repository, "forkhorizon/EXAMPLE"} {
			if got, err := runsFile(name); err != nil || got != want+"/ci-scope/timings/runs/"+key+".json" {
				t.Errorf("%q, %s: %s, error %v", set, name, got, err)
			}
		}
	}
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")
	if got, err := runsFile(repository); err == nil {
		t.Errorf("without a home folder: %s", got)
	}
}
