// What a side leaves running. Both run paths start their commands in sessions of their own, so the end of a side that
// crashed does not end them.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	graceful = time.Second // for what is ending already
	watching = 200 * time.Millisecond
	tries    = 100
	looks    = 5 // that may fail
)

// watch learns the processes of a side until it is told to stop, and then returns.
func (f *family) watch(stop <-chan struct{}) {
	for {
		if all, err := processes(); err == nil { // reap asks again, and reports it
			f.learn(all)
		}
		select {
		case <-stop:
			return
		case <-time.After(watching):
		}
	}
}

// reap kills the processes of a side that ended, but was not waited for, and tells of them, "" when there were none. What
// ends by itself in a moment does not count. It kills only what the side started for certain: another process in the folder
// is named and left alone. After that no stand-in works until the next side starts: one of them would log its call there.
func (s *slot) reap(f *family) (behind string, err error) {
	defer func() { err = errors.Join(err, removeAll(s.current)) }()
	var late time.Time
	failed := 0
	for range tries {
		ours, strangers, err := s.running(f)
		if err != nil {
			failed++
		}
		if late.IsZero() { // after the first look, which takes a second itself on a busy machine
			late = time.Now().Add(graceful)
		}
		over := failed == looks || time.Now().After(late)
		switch {
		case err != nil && len(ours) == 0: // look again
		case len(ours) == 0 && len(strangers) == 0:
			return behind, nil
		case len(ours) == 0 && over:
			return strings.TrimSpace(fmt.Sprintf("%s in its folder run processes that it may not have started, which are left alone: %v", behind, strangers)), nil
		case over:
			behind = "left processes behind, which are killed now;"
		}
		for _, one := range ours {
			if over {
				_ = syscall.Kill(one.pid, syscall.SIGKILL)
			}
		}
		if failed == looks {
			_ = syscall.Kill(-f.side, syscall.SIGKILL) // certain without a look
			return behind, err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return behind, errors.New("cannot stop the processes a side left behind")
}

// running gives the processes of the side, and the numbers of the others in its folder; the former also with an error.
// ponytail: a process that hid its environment, its parent and its folder is not found; that would need the kernel's help.
func (s *slot) running(f *family) (ours []process, strangers []int, err error) {
	inside, err := s.inside() // first: what it finds and the list has not is over
	all, listed := processes()
	carry, read := marked(all, s.folder)
	err = errors.Join(err, listed, read)
	f.know(carry)
	ours = f.learn(all)
	for _, one := range all {
		if slices.Contains(inside, one.pid) && !slices.Contains(ours, one) {
			strangers = append(strangers, one.pid)
		}
	}
	return ours, strangers, err
}

// inside lists this user's processes that are in the folder of the slot, or have their input or output there.
func (s *slot) inside() ([]int, error) {
	command := exec.Command(s.real["lsof"], "-nPw", "-a", "-u", strconv.Itoa(os.Getuid()), "-d", "cwd,0,1,2", "-Fpn")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // away from the signals of the terminal
	output, err := command.Output()
	var found []int
	pid, looked := 0, false
	for line := range strings.Lines(string(output)) {
		line = strings.TrimSuffix(line, "\n")
		if number, is := strings.CutPrefix(line, "p"); is {
			pid, _ = strconv.Atoi(number)
			looked = looked || pid == os.Getpid()
			continue
		}
		name, is := strings.CutPrefix(line, "n")
		if is && pid != os.Getpid() && (name == s.folder || strings.HasPrefix(name, s.folder+"/")) {
			found = append(found, pid)
		}
	}
	if !looked { // it lists this program too, when it works; its exit code says nothing
		return nil, fmt.Errorf("lsof does not list the processes: %w", errors.Join(err, errors.New("this program is not among them")))
	}
	return found, nil
}
