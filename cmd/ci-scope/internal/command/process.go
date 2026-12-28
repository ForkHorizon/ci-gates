// The process of one command: how it is set up, killed and waited for, and what its end means.
package command

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// limits are changed only by tests.
type limits struct {
	capture int64
	timeout time.Duration
	after   func(time.Duration, func()) *time.Timer
	kill    func(group int) error
}

// process is a command that is ready to start.
type process struct {
	cmd    *exec.Cmd
	killed bool          // to be read after its end only
	stuck  chan struct{} // closed when the command goes on after its kill
}

// outputFile has no name from the start: nothing to clean up, however this process ends.
func outputFile() (*os.File, error) {
	file, err := os.CreateTemp("", "ci-scope-output-")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(file.Name()); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func prepare(limited context.Context, spec Spec, file *os.File, limit limits) *process {
	// The command writes to the file itself. Through a pipe node loses what it has not sent when it exits, and makes the
	// writes of other programs that share the pipe fail.
	cmd := exec.CommandContext(limited, program(spec), spec.Argv[1:]...)
	cmd.Args[0], cmd.Dir, cmd.Env = spec.Argv[0], spec.Dir, environment(spec, os.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = spec.Stdin, file, file
	if spec.stdout != nil {
		cmd.Stdout = spec.stdout
	}
	// A session is a process group of its own that also has no terminal to stop at when a tool asks for a password.
	cmd.SysProcAttr, cmd.WaitDelay = &syscall.SysProcAttr{Setsid: true}, inputDelay
	p := &process{cmd: cmd, stuck: make(chan struct{})}
	cmd.Cancel = func() error {
		p.killed = limit.kill(cmd.Process.Pid) == nil
		time.AfterFunc(stuckDelay, func() { // a command of another user: `sudo …`; one that is gone only waits for its input
			if !errors.Is(syscall.Kill(cmd.Process.Pid, 0), syscall.ESRCH) {
				close(p.stuck)
			}
		})
		return os.ErrProcessDone // for Wait: its error is then only that of the input
	}
	return p
}

// wait waits for the end of a command and gives what cmd.Wait says; false when it goes on and cannot be killed.
func wait(cmd *exec.Cmd, stuck <-chan struct{}) (over bool, err error) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return true, err
	case <-stuck:
		return false, nil
	}
}

// ending is how a command ended. A killed command never passes: its children may die first, and then it still ends by
// itself, with any exit code.
func ending(killed bool, cause error, code int) (int, string) {
	switch {
	case killed && cause == errSize:
		return -int(syscall.SIGKILL), KilledSize
	case killed:
		return noResult, KilledTime
	case code == 0:
		return code, OK
	}
	return code, Failed
}

// program finds a bare program name as the command itself would, from its own folder.
func program(spec Spec) string {
	name := spec.Argv[0]
	if strings.Contains(name, "/") {
		return name
	}
	path, set := os.LookupEnv("PATH")
	if !set {
		path = "/bin:/usr/bin" // as Python
	}
	for _, folder := range filepath.SplitList(path) {
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(spec.Dir, folder)
		}
		if file, err := filepath.Abs(filepath.Join(folder, name)); err == nil {
			if found, err := exec.LookPath(file); err == nil {
				return found
			}
		}
	}
	return name
}

func stopped(ctx context.Context, label string) (int, string, string) {
	return noResult, fmt.Sprintf("command stopped (%s): %s", context.Cause(ctx), label), KilledTime
}

// startError names the program and what the system said. The system blames the program for a missing folder too.
func startError(spec Spec, err error) string {
	if _, missing := os.Stat(spec.Dir); spec.Dir != "" && missing != nil {
		err = missing
	}
	var lookup *exec.Error
	var path *fs.PathError
	if errors.As(err, &lookup) {
		err = lookup.Err
	} else if errors.As(err, &path) && path.Op == "fork/exec" {
		err = path.Err
	}
	return "cannot start " + strconv.Quote(spec.Argv[0]) + ": " + err.Error()
}

// exitCode is the code Python gives a process: the signal's number below zero when one ended it.
func exitCode(state *os.ProcessState) int {
	if state == nil {
		return noResult
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return -int(status.Signal())
	}
	return state.ExitCode()
}
