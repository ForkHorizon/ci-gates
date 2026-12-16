// Tests the restart lock file.
package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFutureRestartStampDoesNotBlockForever(t *testing.T) {
	future := float64(time.Now().Add(365*24*time.Hour).UnixNano()) / 1e9
	if recentRestart(future, nil, time.Now()) {
		t.Fatal("a far-future stamp blocks restarts")
	}
	if !recentRestart(float64(time.Now().Add(10*time.Second).UnixNano())/1e9, nil, time.Now()) {
		t.Fatal("a stamp slightly ahead must still count as recent")
	}
}

func TestRestartLockRecognizesLegacyMonotonicMarker(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "Library/Caches/CI-Scope/agent-restart.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("12345.000000000"), 0600); err != nil {
		t.Fatal(err)
	}
	f, refusal := lockRestart()
	if f != nil {
		unlockRestart(f)
		t.Fatal("recent legacy restart was allowed")
	}
	if refusal == "" {
		t.Fatal("missing refusal")
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	f, refusal = lockRestart()
	if f == nil || refusal != "" {
		t.Fatalf("expired legacy marker blocked restart: %s", refusal)
	}
	unlockRestart(f)
}
