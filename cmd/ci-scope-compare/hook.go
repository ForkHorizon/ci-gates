// The hook modes: git itself starts the side, in a real commit or push, so the side has what git gives a hook. The commit
// and the push never happen: the hook always refuses them.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

// hooked is what the hook starts, and where it says how that ended.
type hooked struct {
	Argv                  []string
	Stdout, Stderr, Ended string
}

func (s *slot) order() string { return filepath.Join(s.folder, "hook.json") }

// hook prepares the repository so that the returned git command starts the side.
func (s *slot) hook(ctx context.Context, folder string, m mode, argv []string) ([]string, error) {
	common, err := git(ctx, folder, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	hooks := filepath.Join(strings.TrimSpace(common), "hooks")
	if err := os.MkdirAll(hooks, 0o700); err != nil {
		return nil, err
	}
	raw := compact(hooked{Argv: argv, Stdout: s.order() + ".stdout", Stderr: s.order() + ".stderr", Ended: s.order() + ".ended"})
	if err := os.WriteFile(s.order(), []byte(raw), 0o600); err != nil {
		return nil, err
	}
	// Only once: a commit that the side itself makes is none of ours.
	text := "#!/bin/sh\n[ -e " + quote(s.order()) + " ] || exit 0\nexec " + quote(s.self) + " hook " + quote(s.order()) + "\n"
	if err := os.WriteFile(filepath.Join(hooks, m.hook), []byte(text), 0o700); err != nil {
		return nil, err
	}
	if m.hook == "pre-push" { // git asks the remote for its branches before it starts the hook
		remote := filepath.Join(s.folder, "remote.git")
		if _, err := git(ctx, s.folder, "init", "--quiet", "--bare", "--template=", remote); err != nil {
			return nil, err
		}
		if _, err := git(ctx, folder, "config", "remote.origin.pushurl", remote); err != nil {
			return nil, err
		}
	}
	return append([]string{s.real["git"]}, m.git...), nil
}

// ofHook puts what the hook saw in the place of what git did.
func (s *slot) ofHook(left *ended) error {
	raw, err := os.ReadFile(s.order() + ".ended")
	if err != nil {
		return fmt.Errorf("git did not run the hook to its end: exit %d, %s", left.exit, strings.TrimSpace(string(left.stderr)))
	}
	if err := json.Unmarshal(raw, &left.exit); err != nil {
		return err
	}
	if left.stdout, err = os.ReadFile(s.order() + ".stdout"); err != nil {
		return err
	}
	left.stderr, err = os.ReadFile(s.order() + ".stderr")
	return err
}

// runHook is `ci-scope-compare hook <order>`.
func runHook(args []string, stderr io.Writer) int {
	if err := startHooked(args); err != nil {
		_, _ = fmt.Fprintf(stderr, "ci-scope-compare hook: %s\n", err)
	}
	return 1
}

func startHooked(args []string) error {
	if len(args) != 1 {
		return errors.New("needs its order")
	}
	raw, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var order hooked
	if err := json.Unmarshal(raw, &order); err != nil {
		return err
	}
	if err := os.Remove(args[0]); err != nil {
		return err
	}
	// The side gets the signal too, and this waits for it.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM, os.Interrupt, syscall.SIGHUP)
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil { // the refs of a push, which the installed hook reads
		return err
	}
	stdout, err := os.Create(order.Stdout)
	if err != nil {
		return err
	}
	stderr, err := os.Create(order.Stderr)
	if err != nil {
		return err
	}
	command := exec.Command(order.Argv[0], order.Argv[1:]...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, stdout, stderr
	var exit *exec.ExitError
	if err := command.Run(); err != nil && !errors.As(err, &exit) {
		return err
	}
	return os.WriteFile(order.Ended, []byte(compact(exitOf(command.ProcessState))), 0o600)
}

// exitOf is the exit code, or minus the signal that ended the process.
func exitOf(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return -int(status.Signal())
	}
	return state.ExitCode()
}
