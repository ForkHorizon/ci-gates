// Tests which processes the doctor reports as left behind by a killed test or check.
package doctor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

const testFolder = "/private/var/folders/aa/bb/T/TestFakeGit123/001"

// fakeProcess is one process as ps and lsof show it; row() fills what a case leaves out with a real runaway's values.
type fakeProcess struct {
	pid, ppid, uid                  int
	etime, cpu, cwd, program, shown string
}

func runaway(change func(*fakeProcess)) fakeProcess {
	p := fakeProcess{pid: 4242, ppid: 1, uid: os.Getuid(), etime: "17:50:10", cpu: "130:05.12",
		cwd: testFolder, program: "/bin/bash", shown: "/bin/sh " + testFolder + "/git clone"}
	if change != nil {
		change(&p)
	}
	return p
}

func useProcesses(t *testing.T, processes ...fakeProcess) {
	t.Helper()
	t.Setenv("HOME", "/Users/someone")
	old := leftoverOutput
	t.Cleanup(func() { leftoverOutput = old })
	leftoverOutput = func(name string, args ...string) ([]byte, error) {
		var out strings.Builder
		if name == "/bin/ps" {
			for _, p := range processes {
				fmt.Fprintf(&out, "%5d %5d %5d %11s %9s %s\n", p.pid, p.ppid, p.uid, p.etime, p.cpu, p.shown)
			}
			return []byte(out.String()), nil
		}
		asked := "," + args[len(args)-2] + ","
		for _, p := range processes {
			if strings.Contains(asked, fmt.Sprintf(",%d,", p.pid)) {
				fmt.Fprintf(&out, "p%d\nfcwd\nn%s\n", p.pid, p.cwd)
				if p.program != "" {
					fmt.Fprintf(&out, "ftxt\nn%s\nftxt\nn/usr/lib/dyld\n", p.program)
				}
			}
		}
		return []byte(out.String()), errors.New("exit status 1") // as when one of the processes has just ended
	}
}

func TestLeftoverProcessesAreReported(t *testing.T) {
	home := "/Users/someone"
	for name, tc := range map[string]struct {
		process fakeProcess
		folder  string
	}{
		"go test folder": {runaway(nil), "/private/var/folders/aa/bb/T/TestFakeGit123"},
		"go build folder": {runaway(func(p *fakeProcess) { p.cwd = "/private/tmp/ci/go-build99/b001" }),
			"/private/tmp/ci/go-build99"},
		"worktree": {runaway(func(p *fakeProcess) { p.cwd = home + "/.cache/ci-scope-worktrees/task1/cmd" }),
			home + "/.cache/ci-scope-worktrees/task1"},
		"agent workspace": {runaway(func(p *fakeProcess) {
			p.cwd = home + "/Library/Application Support/CI-Scope/gate-workspaces/a__b/src"
		}), home + "/Library/Application Support/CI-Scope/gate-workspaces/a__b"},
		"agent job folder": {runaway(func(p *fakeProcess) { p.cwd = "/private/tmp/ci-scope-job-77/x" }),
			"/private/tmp/ci-scope-job-77"},
		"only the command line": {runaway(func(p *fakeProcess) { p.cwd = "/" }),
			"/private/var/folders/aa/bb/T/TestFakeGit123"},
		"caught in an exec": {runaway(func(p *fakeProcess) { p.program, p.shown = "", "(bash)" }),
			"/private/var/folders/aa/bb/T/TestFakeGit123"},
		"days old": {runaway(func(p *fakeProcess) { p.etime = "04-00:26:30" }),
			"/private/var/folders/aa/bb/T/TestFakeGit123"},
	} {
		t.Run(name, func(t *testing.T) {
			useProcesses(t, tc.process)
			found, problem := findLeftovers()
			if problem != "" || len(found) != 1 || found[0].pid != 4242 || found[0].folder != tc.folder {
				t.Fatalf("found=%+v problem=%q", found, problem)
			}
		})
	}
}

func TestOtherProcessesAreNotReported(t *testing.T) {
	for name, change := range map[string]func(*fakeProcess){
		"young":             func(p *fakeProcess) { p.cpu = "10:00.00" },
		"live parent":       func(p *fakeProcess) { p.ppid = 900 },
		"parent 11":         func(p *fakeProcess) { p.ppid = 11 },
		"another user":      func(p *fakeProcess) { p.uid++ },
		"agent":             func(p *fakeProcess) { p.program = "/Users/someone/.local/bin/ci-scope-agent" },
		"app":               func(p *fakeProcess) { p.program = "/x/Debug/CI Scope.app/Contents/MacOS/CI Scope" },
		"agent by command":  func(p *fakeProcess) { p.program, p.shown = "", "/Users/someone/.local/bin/ci-scope-agent run" },
		"app by command":    func(p *fakeProcess) { p.program, p.shown = "", "/x y/CI Scope.app/Contents/MacOS/CI Scope" },
		"already ended":     func(p *fakeProcess) { p.cwd = "" },
		"elsewhere":         func(p *fakeProcess) { p.cwd, p.shown = "/", "/System/Finder" },
		"similar folder":    func(p *fakeProcess) { p.cwd, p.shown = "/Users/someone/.cache/ci-scope-worktrees-old/a", "x" },
		"plain temp folder": func(p *fakeProcess) { p.cwd, p.shown = "/private/tmp/work/Tester", "x" },
		"unreadable time":   func(p *fakeProcess) { p.cpu = "130,05" },
	} {
		t.Run(name, func(t *testing.T) {
			// The runaway beside it proves that the list was read at all.
			useProcesses(t, runaway(change), runaway(func(p *fakeProcess) { p.pid = 7 }))
			found, problem := findLeftovers()
			if problem != "" || len(found) != 1 || found[0].pid != 7 {
				t.Fatalf("found=%+v problem=%q", found, problem)
			}
		})
	}
}

func TestPsDurations(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"00:15": 15 * time.Second, "0:04.50": 4500 * time.Millisecond, "297:01.00": 297*time.Minute + time.Second,
		"02:00:01": 2*time.Hour + time.Second, "04-00:26:30": 96*time.Hour + 26*time.Minute + 30*time.Second,
	} {
		if got, ok := psDuration(text); !ok || got != want {
			t.Errorf("%s: %v %v", text, got, ok)
		}
	}
	for _, text := range []string{"", "15", "a:b", "1:2:3:4", "x-00:01"} {
		if got, ok := psDuration(text); ok {
			t.Errorf("%q was read as %v", text, got)
		}
	}
}

func TestDoctorPrintsLeftoversWithoutArguments(t *testing.T) {
	useProcesses(t, runaway(func(p *fakeProcess) { p.shown += " --token abc123 -u me:hunter2 ghp_abcdefghijklmnop" }))
	var out bytes.Buffer
	code := ReportDoctor(&out, DoctorReport{Verdict: core.Verdict{State: "PASSED"}, Secrets: []string{"FakeGit123"}})
	text := out.String()
	for _, want := range []string{"pid 4242", "started 17h50m ago", "used 2h10m of CPU time", "/001/git …", "to stop it: kill 4242\n", "next: check the agent diagnostics above; tell the owner"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %s", want, text)
		}
	}
	for _, secret := range []string{"abc123", "hunter2", "ghp_", "FakeGit123"} {
		if strings.Contains(text, secret) {
			t.Errorf("%q is shown in %s", secret, text)
		}
	}
	if code != 0 {
		t.Errorf("exit=%d: a leftover process says nothing about the agent", code)
	}
}

func TestDoctorJSONListsLeftovers(t *testing.T) {
	read := func() string {
		var out bytes.Buffer
		ReportDoctor(&out, DoctorReport{opts: core.Options{JSON: true}, Verdict: core.Verdict{State: "PASSED"}})
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return string(payload["leftoverProcesses"])
	}
	useProcesses(t, runaway(nil))
	want := `[{"ageMs":64210000,"command":"/bin/sh ` + testFolder + `/git …","cpuMs":7805120,"folder":"/private/var/folders/aa/bb/T/TestFakeGit123","pid":4242,"stop":"kill 4242"}]`
	if got := read(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	useProcesses(t)
	if got := read(); got != "[]" {
		t.Errorf("no leftovers: %s", got)
	}
	leftoverOutput = func(string, ...string) ([]byte, error) { return nil, errors.New("no ps") }
	if got := read(); got != "null" {
		t.Errorf("failed check: %s", got)
	}
}

func TestAFailedLeftoverCheckIsSaid(t *testing.T) {
	useProcesses(t, runaway(nil))
	works := leftoverOutput
	for _, broken := range []string{"/bin/ps", "/usr/sbin/lsof"} {
		leftoverOutput = func(name string, args ...string) ([]byte, error) {
			if name == broken {
				return nil, errors.New("broken")
			}
			return works(name, args...)
		}
		var out bytes.Buffer
		ReportDoctor(&out, DoctorReport{Verdict: core.Verdict{State: "PASSED"}})
		if !strings.Contains(out.String(), "leftover processes: could not be checked") {
			t.Errorf("%s: %s", broken, out.String())
		}
	}
}
