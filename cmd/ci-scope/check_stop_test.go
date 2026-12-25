// Tests that a stopped `ci-scope check` takes the commands it runs with it.
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

func TestAStoppedCheckKillsItsCommands(t *testing.T) {
	if folder := os.Getenv("CI_SCOPE_TEST_STOP_HELPER"); folder != "" {
		checkMain = func([]string, io.Reader, io.Writer, io.Writer) int { return twoCommands(folder) }
		os.Args = []string{"ci-scope", "check"}
		main()
	}
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT} {
		t.Run(signal.String(), func(t *testing.T) {
			t.Parallel()
			folder := t.TempDir()
			check := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAStoppedCheckKillsItsCommands$")
			check.Env = append(os.Environ(), "CI_SCOPE_TEST_STOP_HELPER="+folder)
			if err := check.Start(); err != nil {
				t.Fatal(err)
			}
			first := group(t, folder+"/a")
			t.Cleanup(func() { _ = syscall.Kill(-first, syscall.SIGKILL) })
			second := group(t, folder+"/b")
			t.Cleanup(func() { _ = syscall.Kill(-second, syscall.SIGKILL) })
			if err := check.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			if _ = check.Wait(); check.ProcessState.ExitCode() != 128+int(signal) {
				t.Errorf("exit %d", check.ProcessState.ExitCode())
			}
			for _, id := range []int{first, second} {
				for deadline := time.Now().Add(20 * time.Second); !errors.Is(syscall.Kill(-id, 0), syscall.ESRCH); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("group %d outlived the check", id)
					}
				}
				if left, _ := exec.CommandContext(t.Context(), "pgrep", "-g", strconv.Itoa(id)).Output(); len(left) > 0 {
					t.Errorf("left in group %d: %s", id, left)
				}
			}
		})
	}
}

// twoCommands runs two commands at once, each with a child of its own. Its exit code is not one of a stopped check.
func twoCommands(folder string) int {
	var all sync.WaitGroup
	for _, name := range []string{"a", "b"} {
		all.Go(func() {
			script := `sleep 60 & echo $$ > "$0.new"; mv "$0.new" "$0"; wait`
			command.Run(context.Background(), command.Spec{Argv: []string{"/bin/sh", "-c", script, filepath.Join(folder, name)}})
		})
	}
	all.Wait()
	return 1
}

// group waits until a command has written its process group.
func group(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(path); err == nil {
			id, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
	}
	t.Fatal("the command did not start")
	return 0
}
