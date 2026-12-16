// Test helpers for the hooks: a fake clock and server, throwaway git repositories, and session fixtures.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHook is a scripted server and a simulated clock shared by goroutines.
type fakeHook struct {
	mu            sync.Mutex
	clock         time.Time
	calls         int
	answer        func(now time.Time, calls int) (verdict, error)
	isPushed      bool
	realSleep     time.Duration
	onSleep       func(time.Duration)
	pushedUnknown bool
	heads         map[string]verdict // a fixed answer per head, ahead of answer
	unpushed      map[string]bool    // heads git does not find on the remote, ahead of isPushed
}

func newFakeHook(answer func(now time.Time, calls int) (verdict, error)) *fakeHook {
	return &fakeHook{clock: time.Unix(1_800_000_000, 0), answer: answer, isPushed: true}
}

func (f *fakeHook) now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.clock }

func (f *fakeHook) env() hookEnv {
	return hookEnv{
		now: f.now,
		sleep: func(d time.Duration) {
			if f.realSleep > 0 {
				time.Sleep(f.realSleep)
			}
			if f.onSleep != nil {
				f.onSleep(d)
			}
			f.mu.Lock()
			f.clock = f.clock.Add(d)
			f.mu.Unlock()
		},
		state: func(t target, _ time.Duration) (verdict, error) {
			f.mu.Lock()
			f.calls++
			now, calls := f.clock, f.calls
			fixed, ok := f.heads[t.head]
			f.mu.Unlock()
			if ok {
				return fixed, nil
			}
			return f.answer(now, calls)
		},
		pushed: func(_, head string) (bool, bool) {
			return f.isPushed && !f.unpushed[head] && !f.pushedUnknown, !f.pushedUnknown
		},
	}
}

func (f *fakeHook) advance(d time.Duration) { f.mu.Lock(); f.clock = f.clock.Add(d); f.mu.Unlock() }

func jobState(state string, updatedAt int64) verdict {
	status := map[string]string{"PASSED": "succeeded", "FAILED": "failed", "CANCELLED": "cancelled", "ENVIRONMENT-ERROR": "failed", "RUNNING": "running", "QUEUED": "queued", "AGENT-OFFLINE": "queued", "NEEDS-OWNER": "failed"}[state]
	v := verdict{state: state, detail: "detail of " + state, job: map[string]any{
		"id": "owner%2Frepo~7~" + strings.Repeat("b", 40) + "~" + testHead, "repository": "owner/repo",
		"headSha": testHead, "status": status, "updatedAt": float64(updatedAt), "pullRequest": float64(7),
	}}
	if state == "NEEDS-OWNER" {
		v.requestID = 42
	}
	return v
}

func answerAlways(v verdict) func(time.Time, int) (verdict, error) {
	return func(time.Time, int) (verdict, error) { return v, nil }
}

// sessionWith writes a session file holding targets for owner/repo at testHead.
func sessionWith(t *testing.T, id string, targets ...sessionTarget) {
	t.Helper()
	if err := updateSession(id, func([]sessionTarget) []sessionTarget { return targets }); err != nil {
		t.Fatal(err)
	}
}

func repoTarget(root string, pushedAt time.Time) sessionTarget {
	return sessionTarget{RepositoryRoot: root, Repository: "owner/repo", Head: testHead, PushedAt: pushedAt.UnixMilli()}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// pushedRepo makes a clone of a bare origin named owner/repo at dir and returns its root and HEAD; push decides
// whether the commit reaches the remote.
func pushedRepo(t *testing.T, dir string, push bool) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1") // a system remote.<name>.* setting would be one more remote
	base := t.TempDir()
	origin := filepath.Join(base, "owner", "repo.git")
	if err := os.MkdirAll(origin, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, origin, "init", "-q", "--bare")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "remote", "add", "origin", origin)
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "one")
	if push {
		runGit(t, dir, "push", "-q", "origin", "main")
	}
	root := runGit(t, dir, "rev-parse", "--show-toplevel")
	return root, runGit(t, dir, "rev-parse", "HEAD")
}

func markerExists(v verdict) bool {
	name, _ := shownMarkerName(v, "0")
	_, err := os.Stat(filepath.Join(shownDir(), name))
	return err == nil
}
