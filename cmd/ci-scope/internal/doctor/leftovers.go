// Finds processes that a killed test or check left running on the owner's Mac.
package doctor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// leftoverCPU is the CPU time from which an orphan counts as a runaway.
const leftoverCPU = 10 * time.Minute

// leftoverOutput runs one of the two read-only system tools; tests replace it.
var leftoverOutput = func(name string, args ...string) ([]byte, error) {
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(core.CommandContext, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C") // "0:01.50", never "0:01,50"
	return cmd.Output()
}

const ciScopeApp = "/CI Scope.app/Contents/MacOS/CI Scope"

type leftover struct {
	pid             int
	age, cpu        time.Duration
	command, folder string
}

// findLeftovers lists this user's processes that launchd adopted (parent pid 1), that used more than leftoverCPU and
// that belong to a place where tests and checks run. It goes by the accumulated CPU time: a script that keeps
// exec-ing itself shows 0.0 %cpu. It only reads; nothing here may ever stop a process.
func findLeftovers() ([]leftover, string) {
	// ps writes a line break inside an argument as \012, so a command line cannot forge a row.
	raw, err := leftoverOutput("/bin/ps", "-axwwo", "pid=,ppid=,uid=,etime=,time=,command=")
	if err != nil {
		return nil, "leftover processes: could not be checked (ps failed)"
	}
	var orphans []leftover
	var pids []string
	for _, line := range strings.Split(string(raw), "\n") {
		if process, ok := busyOrphan(line); ok {
			orphans = append(orphans, process)
			pids = append(pids, strconv.Itoa(process.pid))
		}
	}
	if len(orphans) == 0 {
		return nil, ""
	}
	// lsof exits 1 when one of the processes has ended meanwhile, so its output decides and not its exit code.
	raw, _ = leftoverOutput("/usr/sbin/lsof", "-nPw", "-a", "-d", "cwd,txt", "-p", strings.Join(pids, ","), "-Ffn")
	folders, programs := openFiles(string(raw))
	if len(folders) == 0 {
		return nil, "leftover processes: could not be checked (lsof failed)"
	}
	places := checkPlaces()
	var found []leftover
	for _, process := range orphans {
		if folders[process.pid] == "" || ciScopeItself(programs[process.pid], process.command) {
			continue
		}
		process.folder = places.FindString(folders[process.pid])
		if process.folder == "" {
			process.folder = places.FindString(process.command)
		}
		if process.folder = strings.TrimRight(process.folder, "/ "); process.folder != "" {
			found = append(found, process)
		}
	}
	return found, ""
}

// ciScopeItself recognises the agent and the app. lsof names no program for a process caught in the middle of an exec
// (about one call in ten for a script that keeps exec-ing itself); its command line decides then.
func ciScopeItself(program, command string) bool {
	if program == "" {
		program, _, _ = strings.Cut(command, " ")
		if strings.Contains(command, ciScopeApp) {
			return true
		}
	}
	return filepath.Base(program) == "ci-scope-agent" || strings.HasSuffix(program, ciScopeApp)
}

func busyOrphan(line string) (leftover, bool) {
	fields := strings.Fields(line)
	if len(fields) < 6 || fields[1] != "1" || fields[2] != strconv.Itoa(os.Getuid()) {
		return leftover{}, false
	}
	pid, err := strconv.Atoi(fields[0])
	age, ageOK := psDuration(fields[3])
	cpu, cpuOK := psDuration(fields[4])
	if err != nil || !ageOK || !cpuOK || cpu <= leftoverCPU {
		return leftover{}, false
	}
	return leftover{pid: pid, age: age, cpu: cpu, command: strings.Join(fields[5:], " ")}, true
}

// psDuration reads the ps forms [[dd-]hh:]mm:ss and mmm:ss.cc.
func psDuration(text string) (time.Duration, bool) {
	days, clock, hasDays := strings.Cut(text, "-")
	if !hasDays {
		days, clock = "0", text
	}
	total, err := strconv.ParseFloat(days, 64)
	parts := strings.Split(clock, ":")
	if err != nil || len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	if len(parts) == 2 {
		parts = append([]string{"0"}, parts...)
	}
	for i, size := range []float64{24, 60, 60} {
		value, err := strconv.ParseFloat(parts[i], 64)
		if err != nil {
			return 0, false
		}
		total = total*size + value
	}
	return time.Duration(total * float64(time.Second)), true
}

// openFiles reads `lsof -Ffn`: the working folder of each process and its program, the first "txt" file.
func openFiles(raw string) (folders, programs map[int]string) {
	folders, programs = map[int]string{}, map[int]string{}
	pid, kind := 0, ""
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		switch value := line[1:]; line[0] {
		case 'p':
			pid, _ = strconv.Atoi(value)
		case 'f':
			kind = value
		case 'n':
			if kind == "cwd" {
				folders[pid] = value
			} else if programs[pid] == "" {
				programs[pid] = value
			}
		}
	}
	return folders, programs
}

// checkPlaces matches a path inside a folder where tests and checks run, up to the name of the worktree, project or
// test: ~/.cache/ci-scope-worktrees, the agent's gate-workspaces and its job folders in /tmp, and what `go test` makes
// in a temp folder (go-build123, TestName123).
func checkPlaces() *regexp.Regexp {
	var roots []string
	home := core.HomeDir()
	for _, root := range []string{".cache/ci-scope-worktrees", "Library/Application Support/CI-Scope/gate-workspaces"} {
		root = filepath.Join(home, root)
		roots = append(roots, regexp.QuoteMeta(root))
		if real, err := filepath.EvalSymlinks(root); err == nil && real != root {
			roots = append(roots, regexp.QuoteMeta(real))
		}
	}
	temp := `(?:/private)?(?:/tmp|/var/folders/[^/\s]+/[^/\s]+/T|` + regexp.QuoteMeta(filepath.Clean(os.TempDir())) + `)`
	return regexp.MustCompile(`(?:` + strings.Join(roots, "|") + `)(?:/[^/\s]+|/?(?:\s|$))` +
		`|` + temp + `/(?:ci-scope-job-[^/\s]+|(?:[^/\s]+/)*(?:go-build|(?:Test|Benchmark|Fuzz|Example)[^/\s]*?)\d+(?:/|\s|$))`)
}

// shortCommand keeps the program and the paths right after it. Every other argument is dropped: it can hold a token
// in a form no pattern knows (`--token abc`, `-u user:password`).
func shortCommand(command string, secrets []string) string {
	words := strings.Fields(command)
	kept := 1
	for kept < len(words) && strings.HasPrefix(words[kept], "/") {
		kept++
	}
	short := []rune(core.Redact(strings.Join(words[:kept], " "), secrets))
	if len(short) > 200 {
		return string(short[:200]) + "…"
	}
	if kept < len(words) {
		return string(short) + " …"
	}
	return string(short)
}

// leftoverReport gives the lines for people and the same facts for --json, where null means "could not be checked".
func leftoverReport(secrets []string) ([]string, []any) {
	found, problem := findLeftovers()
	if problem != "" {
		return []string{problem}, nil
	}
	lines, rows := []string{}, []any{}
	for _, process := range found {
		command, folder := shortCommand(process.command, secrets), core.Redact(process.folder, secrets)
		stop := fmt.Sprintf("kill %d", process.pid)
		age, cpu := process.age.Milliseconds(), process.cpu.Milliseconds()
		lines = append(lines, fmt.Sprintf("leftover process: pid %d, started %s ago, used %s of CPU time, from %s: %s — to stop it: %s",
			process.pid, core.Age(age), core.Age(cpu), folder, command, stop))
		rows = append(rows, map[string]any{"pid": process.pid, "ageMs": age, "cpuMs": cpu, "folder": folder, "command": command, "stop": stop})
	}
	return lines, rows
}
