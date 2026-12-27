// The process groups of the running commands, so stopping the run stops them too: each command has its own session,
// out of reach of whoever stops this process (the agent's group kill, Ctrl-C in a terminal).
package command

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type groups struct {
	returning sync.RWMutex // a stop takes these two for good
	starting  sync.RWMutex // held for reading while a command starts, which can take long: a new program is checked first
	mu        sync.Mutex
	ids       map[int]bool
}

var running = groups{ids: map[int]bool{}}

// start starts a command and registers its group in one step, so a stop never misses a command that just started.
func (g *groups) start(cmd *exec.Cmd) error {
	g.starting.RLock()
	defer g.starting.RUnlock()
	if err := cmd.Start(); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ids[cmd.Process.Pid] = true
	return nil
}

func (g *groups) forget(id int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.ids, id)
}

// mayReturn holds up a Run that ends after a stop, for ever: it would report a killed command as a failed check while
// this process ends.
func (g *groups) mayReturn() {
	g.returning.RLock()
	defer g.returning.RUnlock()
}

// stop kills every group: first those that run, then one that was still starting. No command starts after it.
func (g *groups) stop() {
	g.returning.Lock()
	g.killAll()
	g.starting.Lock()
	g.killAll()
}

func (g *groups) killAll() {
	g.mu.Lock()
	defer g.mu.Unlock()
	var all sync.WaitGroup
	for id := range g.ids {
		all.Go(func() { _ = kill(id) })
	}
	all.Wait()
}

// kill ends every process of a group. One signal misses a process that is just being forked, so it is sent until nobody
// is left to get it; a process the system cannot end does not hold this up for ever. Its error is that of the first one.
func kill(group int) error {
	first := syscall.Kill(-group, syscall.SIGKILL)
	for err, tries := first, 0; err == nil && tries < 2000; tries++ {
		time.Sleep(time.Millisecond)
		err = syscall.Kill(-group, syscall.SIGKILL)
	}
	return first
}

// StopOnSignal makes SIGTERM, SIGHUP and SIGINT kill every running command and end this process with 128 + signal.
// Only for the process of `ci-scope check`; what it deferred does not run, so its temporary folder is one of TempFolder.
func StopOnSignal() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	go func() {
		number, _ := (<-signals).(syscall.Signal)
		running.stop()
		folders.stop()
		os.Exit(128 + int(number))
	}()
}

type tempFolders struct {
	mu    sync.Mutex // a stop takes it for good
	paths map[string]bool
}

var folders = tempFolders{paths: map[string]bool{}}

// TempFolder makes a temporary folder, with an absolute path, that is gone after remove and after a stop.
func TempFolder(prefix string) (path string, remove func(), err error) {
	folders.mu.Lock()
	defer folders.mu.Unlock()
	path, err = os.MkdirTemp("", prefix)
	if err != nil {
		return "", nil, err
	}
	if path, err = filepath.Abs(path); err != nil {
		return "", nil, err
	}
	folders.paths[path] = true
	return path, func() {
		folders.mu.Lock()
		defer folders.mu.Unlock()
		delete(folders.paths, path)
		_ = os.RemoveAll(path) // allow-no-ignored-error: a leftover in the temporary folder harms nothing
	}, nil
}

// stop removes the folders. A file the run writes at this very moment can stay, in the system's temporary folder.
func (f *tempFolders) stop() {
	f.mu.Lock()
	for path := range f.paths {
		_ = os.RemoveAll(path) // allow-no-ignored-error: this process ends now
	}
}
