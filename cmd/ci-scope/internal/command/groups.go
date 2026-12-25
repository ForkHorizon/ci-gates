// The process groups of the running commands, so stopping the run stops them too: each command has its own session,
// out of reach of whoever stops this process (the agent's group kill, Ctrl-C in a terminal).
package command

import (
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
)

type groups struct {
	mu  sync.Mutex
	ids map[int]bool
}

var running = groups{ids: map[int]bool{}}

// start starts a command and registers its group in one step, so a stop never misses a command that just started.
func (g *groups) start(cmd *exec.Cmd) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := cmd.Start(); err != nil {
		return err
	}
	g.ids[cmd.Process.Pid] = true
	return nil
}

func (g *groups) forget(id int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.ids, id)
}

// stop kills every group and never lets go of the lock: no command starts after it, and no Run returns to report a
// killed command as a failed check while this process ends.
func (g *groups) stop() {
	g.mu.Lock()
	for id := range g.ids {
		_ = kill(id)
	}
}

func kill(group int) error { return syscall.Kill(-group, syscall.SIGKILL) }

// StopOnSignal makes SIGTERM, SIGHUP and SIGINT kill every running command and end this process with 128 + signal.
// Only for the process of `ci-scope check`.
func StopOnSignal() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	go func() {
		number, _ := (<-signals).(syscall.Signal)
		running.stop()
		os.Exit(128 + int(number))
	}()
}
