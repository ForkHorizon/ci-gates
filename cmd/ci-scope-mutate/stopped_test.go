// Tests that a go command that is stopped leaves no work folder.
package main

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// hangs adds a test that never ends when Larger is wrong, or always. It gives the file in which that test first names the
// work folder.
func hangs(t *testing.T, dir, when string) string {
	t.Helper()
	started := filepath.Join(t.TempDir(), "started")
	t.Setenv("STARTED", started)
	write(t, filepath.Join(dir, "hang_test.go"), `package weak

import (
	"fmt"
	"os"
	"testing"
	"time"
)

func TestHang(t *testing.T) {
	if `+when+` {
		for i := range 3000 { // removing them takes a while
			if err := os.WriteFile(fmt.Sprintf("%s/%d", os.Getenv("GOTMPDIR"), i), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(os.Getenv("STARTED"), []byte(os.Getenv("GOTMPDIR")), 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
	}
}
`)
	return started
}

func TestAGoThatIsStoppedLeavesNoWork(t *testing.T) {
	t.Run("not stopped", func(t *testing.T) {
		dir, tmp := weak(t), private(t)
		if found, err := goTest(t.Context(), dir, time.Minute); err != nil || found.passed == 0 {
			t.Errorf("%+v, %v", found, err)
		}
		expectEmpty(t, tmp)
	})
	t.Run("timeout", func(t *testing.T) {
		dir := weak(t)
		write(t, filepath.Join(dir, "loop_test.go"), "package weak\n\nfunc init() {\n\tfor {\n\t}\n}\n")
		tmp := private(t)
		found, err := goTest(t.Context(), dir, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		expect(t, found.failed, timedOut)
		expectEmpty(t, tmp)
	})
	t.Run("interrupted", func(t *testing.T) {
		dir := weak(t)
		started, tmp := hangs(t, dir, "true"), private(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			for !exists(started) && ctx.Err() == nil {
				time.Sleep(time.Millisecond)
			}
			cancel()
		}()
		if found, err := goTest(ctx, dir, time.Minute); err == nil || err.Error() != "interrupted" {
			t.Errorf("%+v, %v", found, err)
		}
		expectEmpty(t, tmp)
	})
	t.Run("the tool gets a signal", signalledToolLeavesNoWork)
}

func signalledToolLeavesNoWork(t *testing.T) {
	dir := weak(t)
	original := contents(t, dir)[filepath.Join(dir, "weak.go")]
	started, tmp := hangs(t, dir, "Larger(2, 1) != 2 || Larger(1, 2) != 2"), private(t)
	command, ended := startTool(t, dir, os.Args[0])
	var work string
	waitFor(t, "a test that hangs", func() bool {
		text, err := os.ReadFile(started)
		work = string(text)
		return err == nil && work != ""
	})
	all, err := os.ReadDir(work)
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "removal", func() bool {
		select {
		case <-ended: // without removing anything: expectEmpty tells
			return true
		default:
		}
		left, _ := os.ReadDir(work)
		return len(left) < len(all)
	})
	if contents(t, dir)[filepath.Join(dir, "weak.go")] != original {
		t.Error("the work is removed while the mutant is still in place")
	}
	<-ended
	if code := command.ProcessState.ExitCode(); code != exitInterrupted {
		t.Errorf("exit %d", code)
	}
	expectEmpty(t, tmp)
}
