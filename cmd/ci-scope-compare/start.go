// The process of a side.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

// ended is what a side left.
type ended struct {
	exit           int // minus the signal that ended it
	stdout, stderr []byte
	calls          []byte
	posts          []string
	behind         string // about processes that still ran, "" without any
}

// leftBehind is an error that somebody has to know of even when the tool was stopped.
type leftBehind struct{ error }

// with adds what this side left behind to its error, if there is one.
func (e ended) with(name string, err error) error {
	switch {
	case e.behind == "":
		return err
	case err == nil:
		return leftBehind{fmt.Errorf("%s ended with exit %d and %s", name, e.exit, e.behind)}
	}
	return leftBehind{fmt.Errorf("%w; %s", err, e.behind)}
}

// start runs a side to its end. Its output goes to files: a process it left behind could hold a pipe open. What it left
// behind is in the result, also with an error.
func (s *slot) start(ctx context.Context, folder string, argv, env []string) (ended, error) {
	var left ended
	limited, cancel := context.WithTimeout(ctx, s.o.timeout)
	defer cancel()
	stdout, err := os.Create(filepath.Join(s.folder, "stdout"))
	if err != nil {
		return left, err
	}
	defer func() { _ = stdout.Close() }()
	stderr, err := os.Create(filepath.Join(s.folder, "stderr"))
	if err != nil {
		return left, err
	}
	defer func() { _ = stderr.Close() }()
	command := inGroup(limited, argv)
	command.Dir, command.Env, command.Stdout, command.Stderr = folder, env, stdout, stderr
	if err := command.Start(); err != nil {
		return left, err
	}
	kin := newFamily(command.Process.Pid)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() { kin.watch(stop); close(stopped) }()
	unwaited := waitable(command.Process.Pid)
	over := limited.Err() != nil // now: stopping what it left takes time too
	close(stop)
	<-stopped
	left.behind, err = s.reap(kin)
	err = errors.Join(unwaited, err)
	failure := command.Wait() // it may also tell that the time ended during the cleaning
	switch {
	case err != nil:
		return left, leftBehind{errors.Join(ctx.Err(), err)}
	case ctx.Err() != nil:
		return left, fmt.Errorf("was stopped: %w", ctx.Err())
	case over:
		return left, fmt.Errorf("ran longer than %s", s.o.timeout)
	case command.ProcessState == nil:
		return left, failure
	}
	left.exit = exitOf(command.ProcessState)
	if left.stdout, err = os.ReadFile(stdout.Name()); err != nil {
		return left, err
	}
	left.stderr, err = os.ReadFile(stderr.Name())
	return left, err
}

// waitable returns when the process ended, and leaves it to be waited for.
func waitable(pid int) error {
	const byNumber = 1 // P_PID
	var info [16]uint64
	for {
		_, _, err := syscall.Syscall6(syscall.SYS_WAITID, byNumber, uintptr(pid), uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		if err == 0 {
			return nil
		}
		if err != syscall.EINTR {
			return err
		}
	}
}

// inGroup is a command in a process group of its own, which is told to stop at the end of ctx.
func inGroup(ctx context.Context, argv []string) *exec.Cmd {
	command := exec.CommandContext(ctx, argv[0], argv[1:]...)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { // it stops its own commands
		if err := command.Process.Signal(syscall.Signal(0)); err != nil { // over: its number may be another's
			return err
		}
		return syscall.Kill(-command.Process.Pid, syscall.SIGTERM)
	}
	command.WaitDelay = 10 * time.Second
	return command
}
