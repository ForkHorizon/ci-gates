// A git that a signal ended.
package gitfiles

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestAKilledGitIsAnErrorWithItsOwnWordsOrItsSignal(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("PATH", folder)
	const listing = "cannot list the files of the repository: "
	for script, want := range map[string][2]string{
		"kill -KILL $$":                     {"cannot run git: git command failed", listing + "git ls-files exited with -9"},
		"echo 'BUG: x.c:1' >&2; kill -9 $$": {"cannot run git: BUG: x.c:1", listing + "BUG: x.c:1"},
	} {
		if err := os.WriteFile(folder+"/git", []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if got, err := Ask(t.Context(), folder, "status"); err == nil || err.Error() != want[0] {
			t.Errorf("%s: %q, error %v", script, got, err)
		}
		if got, err := List(t.Context(), folder); err == nil || err.Error() != want[1] {
			t.Errorf("%s: %q, error %v", script, got, err)
		}
		if took := time.Since(start); took > 25*time.Second { // SIGKILL was for git alone: no wait for a signal of our own
			t.Errorf("%s: it took %s", script, took)
		}
	}
}

func TestAStopThatWasNoticedIsNotWaitedFor(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var ended *exec.ExitError
	if err := exec.Command("/bin/sh", "-c", "kill -TERM $$").Run(); !errors.As(err, &ended) {
		t.Fatal(err)
	}
	start := time.Now()
	letEnd(ctx, ended)
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("it took %s", took)
	}
}
