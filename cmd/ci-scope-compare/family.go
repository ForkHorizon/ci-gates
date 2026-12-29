// Which processes a side started. A folder shows nothing: the owner may have a shell or an editor open in it.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// process is one of this user's. A number alone may be another process a moment later.
type process struct {
	pid, parent, group int
	started            string
}

// identity is what stays the same as long as the process lives.
func (p process) identity() process { return process{pid: p.pid, started: p.started} }

// family is what one side started: its process and, seen from time to time while it runs, theirs. The process leads a group,
// whose number nobody else can get before this program waited for that process: until then all of the group is the side's.
type family struct {
	sync.Mutex
	side  int
	known map[process]bool
}

func newFamily(side int) *family {
	return &family{side: side, known: map[process]bool{}}
}

// learn adds the children of known processes and what is in one process group with them, and returns all known ones that
// live. A group without a known process that lives now proves nothing: its number may have been given again.
func (f *family) learn(all []process) []process {
	f.Lock()
	defer f.Unlock()
	by := map[int]process{}
	for _, one := range all {
		by[one.pid] = one
	}
	groups := map[int]bool{}
	ours := func(one process) bool {
		if f.known[one.identity()] || one.group == f.side {
			return true
		}
		if parent, lives := by[one.parent]; lives && f.known[parent.identity()] {
			return true
		}
		return groups[one.group]
	}
	var found []process
	seen := map[int]bool{}
	for more := true; more; {
		more = false
		for _, one := range all {
			if !seen[one.pid] && one.pid != os.Getpid() && ours(one) {
				seen[one.pid], more = true, true
				f.known[one.identity()], groups[one.group] = true, true
				found = append(found, one)
			}
		}
	}
	return found
}

// know adds processes that carry the mark of the side.
func (f *family) know(marked []process) {
	f.Lock()
	defer f.Unlock()
	for _, one := range marked {
		f.known[one.identity()] = true
	}
}

// processes lists this user's processes, without those that ended and wait for their parent to notice.
func processes() ([]process, error) {
	lines, err := ps("-xo", "pid=,ppid=,pgid=,stat=,lstart=")
	if err != nil {
		return nil, err
	}
	var all []process
	for _, line := range lines {
		words := strings.Fields(line)
		if len(words) < 5 || strings.HasPrefix(words[3], "Z") {
			continue
		}
		one := process{started: strings.Join(words[4:], " ")}
		for at, number := range []*int{&one.pid, &one.parent, &one.group} {
			if *number, err = strconv.Atoi(words[at]); err != nil {
				return nil, fmt.Errorf("ps: %q: %w", line, err)
			}
		}
		all = append(all, one)
	}
	return all, nil
}

// lister is a variable for the test of what happens when it fails.
var lister = "/bin/ps"

func ps(args ...string) ([]string, error) {
	command := exec.Command(lister, append(args, "-U", strconv.Itoa(os.Getuid()))...)
	command.Env = []string{"LC_ALL=C"}
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // away from the signals of the terminal
	output, err := command.Output()
	lines := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
	if err != nil || len(lines) < 2 {
		return nil, fmt.Errorf("ps does not list the processes: %w", errors.Join(err, errors.New("it needs to")))
	}
	return lines, nil
}

// markName is a variable that a side starts with and that nothing else has. The system hides the environment of its own
// programs, like /bin/sh, so the mark is only one of the ways to know a process.
const markName = "COMPARE_SIDE"

// marked are the processes with the mark in their environment; one that only names it in its arguments is not.
func marked(all []process, mark string) ([]process, error) {
	texts := [2]map[string]string{}
	for at, options := range []string{"-xwwo", "-xEwwo"} {
		lines, err := ps(options, "pid=,command=")
		if err != nil {
			return nil, err
		}
		texts[at] = map[string]string{}
		for _, line := range lines {
			pid, text, _ := strings.Cut(strings.TrimLeft(line, " "), " ")
			texts[at][pid] = text
		}
	}
	var found []process
	for _, one := range all {
		pid := strconv.Itoa(one.pid)
		plain, listed := texts[0][pid]
		environment, same := strings.CutPrefix(texts[1][pid], plain)
		if listed && same && strings.Contains(environment+" ", " "+markName+"="+mark+" ") {
			found = append(found, one)
		}
	}
	return found, nil
}
