// Tests how a step's runner is asked for its tests, against Python's answers and with programs that stand
// in for the runners.
package teststep

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

// countRow is the output of a listing and the number of its tests.
type countRow struct {
	runner, stdout string
	file           *string
	count          *int
}

func (r *countRow) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &[]any{&r.runner, &r.stdout, &r.file, &r.count})
}

func TestAListingIsReadAsInPython(t *testing.T) {
	t.Parallel()
	for _, row := range readListings(t).Counts {
		path := filepath.Join(t.TempDir(), "tests.json")
		if row.file != nil {
			if err := os.WriteFile(path, []byte(*row.file), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := parseListing(row.runner, row.stdout, path); !reflect.DeepEqual(got, row.count) {
			t.Errorf("%s %q %v: %v, want %v", row.runner, row.stdout, row.file, show(got), show(row.count))
		}
	}
}

func show(count *int) string {
	if count == nil {
		return "none"
	}
	return fmt.Sprint(*count)
}

func TestAListedFileThatIsNoTextIsNotRead(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	pipe, large, broken := filepath.Join(folder, "pipe"), filepath.Join(folder, "large"), filepath.Join(folder, "broken")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(large, []byte("[1]"+strings.Repeat(" ", maxListed)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte("[\"\xff\"]"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pipe, large, broken} {
		if got := parseListing(vitest, "", path); got != nil {
			t.Errorf("%s: %d", filepath.Base(path), *got)
		}
	}
}

// lane is a tests lane with one step whose command finds these programs, and the spec of that command.
func lane(t *testing.T, runner, script string, programs map[string]string) (*Plan, command.Spec, *strings.Builder) {
	t.Helper()
	root, events := t.TempDir(), &strings.Builder{}
	for name, body := range programs {
		if err := os.WriteFile(filepath.Join(root, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	next := shell("export PATH=.:/usr/bin:/bin; " + script)
	plan := NewPlan("o/r", checkspec.Spec{ID: "project-tests", Steps: []checkspec.Step{{Name: "unit", Runner: runner}}}, []checkspec.Command{next}, nil)
	plan.steps[0].total = new(40) // remembered
	return plan, command.Spec{Argv: next.Argv, Dir: root, Check: "project-tests", Activity: events}, events
}

func TestWhatAListingLeavesInThePlan(t *testing.T) {
	t.Parallel()
	for name, row := range map[string]struct {
		runner, script, program string
		silent                  bool
		total                   int
		status                  string
	}{
		"a count":                     {"cargo", "cargo test", "echo '3 tests, 1 benchmark'", false, 4, listedTests},
		"no test":                     {"cargo", "cargo test", "echo '0 tests, 0 benchmarks'", false, 0, listedTests},
		"a bare cargo test":           {"other", "cargo test", "echo '3 tests, 0 benchmarks'", false, 3, listedTests},
		"nobody listens":              {"cargo", "cargo test", "touch ran", true, 40, ""},
		"it fails":                    {"cargo", "cargo test", "echo '3 tests, 0 benchmarks'; exit 101", false, 40, failedList},
		"it says nothing":             {"cargo", "cargo test", "echo hello", false, 40, noCount},
		"a warning is no test":        {"swift", "swift test", "echo 'Package.swift:5:1: warning: deprecated' >&2; echo 'Core.Suite/a()'", false, 1, listedTests},
		"pytest finds nothing":        {pytest, "pytest", "echo 'no tests collected in 0.01s'; exit 5", false, 0, listedTests},
		"pytest finds and exits 5":    {pytest, "pytest", "echo '3 tests collected'; exit 5", false, 40, failedList},
		"pytest cannot load a file":   {pytest, "pytest", "echo 'no tests collected, 1 error in 0.5s'; exit 2", false, 40, failedList},
		"cargo finds none, exits 5":   {"cargo", "cargo test", "echo '0 tests, 0 benchmarks'; exit 5", false, 40, failedList},
		"a runner that cannot list":   {node, "node --test", "touch ran", false, 40, ""},
		"a command that would run":    {"cargo", "cargo test > out", "touch ran", false, 40, ""},
		"a failed one that announced": {pytest, "pytest", `echo '::ci-scope-progress:: {"step":"pytest","current":0,"total":7}' >&2; exit 3`, false, 40, failedList},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			plan, spec, _ := lane(t, row.runner, row.script, map[string]string{strings.Fields(row.script)[0]: row.program})
			if row.silent {
				spec.Activity = nil
			}
			got := plan.List(t.Context(), 0, spec)
			one := plan.steps[0]
			if got.Status != row.status || *one.total != row.total || one.listed != (row.status == listedTests) {
				t.Errorf("%q, total %d, listed %v; want %+v", got.Status, *one.total, one.listed, row)
			}
			if got.Started.IsZero() != (row.status == "") || got.Finished.Before(got.Started) {
				t.Errorf("from %v to %v", got.Started, got.Finished)
			}
			if _, err := os.Stat(filepath.Join(spec.Dir, "ran")); err == nil {
				t.Error("something ran")
			}
			if plan.Begin(0, ""); plan.expected != 0 != (one.listed && row.total > 0) {
				t.Errorf("expects %d", plan.expected)
			}
		})
	}
}

// TestAListingThatRunsTooLongGivesNoCount: the end of its time comes from outside here; command tests the ten minutes.
func TestAListingThatRunsTooLongGivesNoCount(t *testing.T) {
	t.Parallel()
	plan, spec, _ := lane(t, "swift", "swift test", map[string]string{"swift": `[ "$2" ] && echo A.b && exec sleep 60; echo ran`})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if got := plan.List(ctx, 0, spec); got.Status != failedList || *plan.steps[0].total != 40 || plan.steps[0].listed {
		t.Errorf("%q, total %d", got.Status, *plan.steps[0].total)
	}
	if ended := command.Run(t.Context(), spec); ended.Output != "ran\n" {
		t.Errorf("the step: %+v", ended)
	}
}

func TestTheProgressOfAListingIsNoTestCount(t *testing.T) {
	t.Parallel()
	const build = `echo '    Building [=> ] 3/9: core' >&2; echo '1 test, 0 benchmarks'`
	const marked = `echo '::ci-scope-progress:: {"step":"lint","detail":"x"}' >&2; echo '1 test, 0 benchmarks'`
	for program, want := range map[string]string{build: `"step":"build","current":3,"total":9,"detail":"unit · core"`, marked: `"step":"lint","detail":"x"`} {
		plan, spec, events := lane(t, "cargo", "cargo test", map[string]string{"cargo": program})
		plan.List(t.Context(), 0, spec)
		lines := strings.Split(events.String(), "\n")
		if len(lines) != 3 || !strings.Contains(lines[0], `"step":"counting tests","detail":"unit"`) || !strings.Contains(lines[1], want) {
			t.Errorf("%q", lines)
		}
		if plan.place() != "unit" {
			t.Error("the step's own markers have no place")
		}
	}
}

// TestTheListingOfAnotherCheckKeepsItsPlace: only a tests lane shows the build of its listing as one.
func TestTheListingOfAnotherCheckKeepsItsPlace(t *testing.T) {
	t.Parallel()
	_, spec, events := lane(t, "other", "cargo test", map[string]string{"cargo": `echo '::ci-scope-progress:: {"step":"lint"}' >&2; echo '1 test, 0 benchmarks'`})
	plan := NewPlan("o/r", checkspec.Spec{ID: "rust-quality"}, []checkspec.Command{{Argv: spec.Argv}, shell("true")}, nil)
	if got := plan.List(t.Context(), 0, spec); got.Status != listedTests || !strings.Contains(events.String(), `"step":"cargo test 1/2","detail":"lint"`) {
		t.Errorf("%q, %s", got.Status, events)
	}
}

func TestTheFileOfAListingIsRemoved(t *testing.T) {
	t.Parallel()
	plan, spec, _ := lane(t, vitest, "npx vitest run", map[string]string{"npx": `echo "$*" > args; echo '[1,2]' > "${3#--json=}"`})
	if got := plan.List(t.Context(), 0, spec); got.Status != listedTests || *plan.steps[0].total != 2 {
		t.Errorf("%+v, total %d", got, *plan.steps[0].total)
	}
	args, err := os.ReadFile(filepath.Join(spec.Dir, "args"))
	path, found := strings.CutPrefix(strings.TrimSpace(string(args)), "vitest list --json=")
	if err != nil || !found {
		t.Fatalf("%q, error %v", args, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("%s: %v", path, err)
	}
}

// TestUnittestIsLoadedAndNothingRuns has the project's own Python load the module of the gates copy.
func TestUnittestIsLoadedAndNothingRuns(t *testing.T) {
	t.Parallel()
	scripts, err := filepath.Abs("../../../../scripts")
	if err != nil {
		t.Fatal(err)
	}
	plan, spec, _ := lane(t, unittest, "true", nil)
	spec.Argv, spec.Scripts, spec.Extra = []string{"python3", "-m", "unittest", "discover", "-s", "suite"}, scripts, []string{"PYTHONPATH=lib"}
	for name, text := range map[string]string{
		"lib/helper.py":   "",
		"suite/test_a.py": "import unittest, helper\nclass A(unittest.TestCase):\n    def test_x(self): open('ran', 'w').close()\n    def test_y(self): pass\n",
		"suite/b.py":      "import unittest\nclass B(unittest.TestCase):\n    def test_z(self): pass\n",
	} {
		path := filepath.Join(spec.Dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := plan.List(t.Context(), 0, spec); got.Status != listedTests || *plan.steps[0].total != 2 {
		t.Errorf("%+v, total %d", got, *plan.steps[0].total)
	}
	if _, err := os.Stat(filepath.Join(spec.Dir, "ran")); err == nil {
		t.Error("the listing ran a test")
	}
}

func TestThePythonPathOfAListing(t *testing.T) {
	t.Setenv("PYTHONPATH", "")
	extra := append(make([]string, 0, 9), "A=1")
	for name, row := range map[string]struct {
		extra []string
		env   string
		want  string
	}{
		"none":               {extra, "", "PYTHONPATH=/s"},
		"of this process":    {extra, "/p", "PYTHONPATH=/s:/p"},
		"of the command":     {[]string{"PYTHONPATH=/a", "PYTHONPATH=/b"}, "/p", "PYTHONPATH=/s:/b"},
		"the command's none": {[]string{"PYTHONPATH="}, "/p", "PYTHONPATH=/s"},
	} {
		t.Setenv("PYTHONPATH", row.env)
		if got := withPythonPath(row.extra, "/s"); got[len(got)-1] != row.want || len(got) != len(row.extra)+1 {
			t.Errorf("%s: %q, want %q", name, got, row.want)
		}
	}
	if extra[:2][1] != "" {
		t.Error("the environment of the command itself was changed")
	}
}
