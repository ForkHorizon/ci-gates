// Tests what the system's answers mean, the limits of an overloaded Mac, and the texts of a report.
package machine

import (
	"context"
	"encoding/binary"
	"runtime"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// at is a reading with this 1-minute load on 10 cores.
func at(load float64, memory string) Reading {
	return Reading{Load: &Load{load, 9.5, 8}, Cores: 10, Memory: memory, Swap: &Swap{Used: 1 << 30, Total: 4 << 30}, Display: On, Screen: Unlocked}
}

func TestOverloaded(t *testing.T) {
	noLoad, noCores := at(0, Normal), at(500, Normal)
	noLoad.Load, noCores.Cores = nil, 0
	for name, row := range map[string]struct {
		reading Reading
		want    bool
	}{
		"below the limit":           {at(19.9, Normal), false},
		"two per core":              {at(20, Normal), true},
		"the lowest load that hurt": {at(32, Normal), true},
		"memory warning":            {at(1, Warning), true},
		"memory critical":           {at(1, Critical), true},
		"memory unknown":            {at(1, Unknown), false},
		"load unknown":              {noLoad, false},
		"cores unknown":             {noCores, false},
	} {
		if got := row.reading.Overloaded(); got != row.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestTheSystemsAnswers(t *testing.T) {
	load := make([]byte, 24)
	for place, value := range []uint32{2048 * 32, 1024, 0} {
		binary.LittleEndian.PutUint32(load[4*place:], value)
	}
	if loadOf(load) != nil {
		t.Error("a scale of 0 gave a load")
	}
	binary.LittleEndian.PutUint64(load[16:], 2048)
	if got := loadOf(load); got == nil || *got != (Load{32, 0.5, 0}) {
		t.Errorf("load %v", got)
	}
	swap := make([]byte, 32)
	binary.LittleEndian.PutUint64(swap, 7)
	binary.LittleEndian.PutUint64(swap[8:], 2)
	binary.LittleEndian.PutUint64(swap[16:], 5)
	if got := swapOf(swap); got == nil || *got != (Swap{Used: 5, Total: 7}) {
		t.Errorf("swap %v", got)
	}
	if loadOf(load[:23]) != nil || swapOf(nil) != nil {
		t.Error("a short answer was read")
	}
	for level, want := range map[uint32]string{0: Unknown, 1: Normal, 2: Warning, 3: Unknown, 4: Critical} {
		if got := memoryOf(level); got != want {
			t.Errorf("level %d: %s", level, got)
		}
	}
	for printed, want := range map[string][2]string{
		"0 0\n": {On, Unlocked}, "1 1\n": {Off, Locked}, "? 1\n": {Unknown, Locked}, "1 ?": {Off, Unknown},
		"": {Unknown, Unknown}, "execution error": {Unknown, Unknown},
	} {
		if display, screen := screenOf(printed); display != want[0] || screen != want[1] {
			t.Errorf("%q: %s, %s", printed, display, screen)
		}
	}
}

// TestReadAsksThisMac judges no value: only that the system's structs still have the sizes they are read by.
func TestReadAsksThisMac(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Logf("%s is not read", runtime.GOOS)
		return
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if got := Read(ended); got.Display != Unknown || got.Screen != Unknown {
		t.Errorf("a run that was stopped still asked for the display: %+v", got)
	}
	if got := Read(t.Context()); got.Load == nil || got.Swap == nil || got.Cores < 1 || got.Memory == Unknown {
		t.Errorf("%+v", got)
	}
}

func TestTheTextOfAReading(t *testing.T) {
	if got, want := at(107.25, Warning).String(), "load 107.2/9.5/8.0 on 10 cores, memory warning, swap 1.0/4.0 GB, display on, unlocked"; got != want {
		t.Errorf("%q", got)
	}
	nothing := Reading{Memory: Unknown, Display: Unknown, Screen: Unknown}
	if got, want := nothing.String(), "load unknown, memory unknown, swap unknown, display unknown, lock unknown"; got != want {
		t.Errorf("%q", got)
	}
}

func TestTheNoteOfARun(t *testing.T) {
	high, low := at(107, Warning), at(3, Normal)
	tests := func(first Reading, again *Rerun) Failure {
		return Failure{Check: "project-tests", Step: 1, Tests: true, Reading: first, Rerun: again}
	}
	lint := Failure{Check: "go-quality", Step: 2, Reading: high}
	for name, row := range map[string]struct {
		failures []Failure
		failed   []string
		want     string // how the note begins
	}{
		"passed":                         {nil, nil, "Mac at start: load 3.0/9.5/8.0 on 10 cores"},
		"passed the second time":         {[]Failure{tests(high, &Rerun{Status: Passed, Reading: low})}, nil, "1 unstable under load; Mac at start: load 3.0"},
		"failed on a quiet Mac":          {[]Failure{tests(low, nil)}, []string{"project-tests"}, "Mac when project-tests failed: load 3.0/"},
		"failed twice, overloaded":       {[]Failure{tests(high, &Rerun{Status: Failed, Reading: at(88, Normal)})}, []string{"project-tests"}, "Mac overloaded when project-tests failed twice: load 88.0/"},
		"failed again when quiet":        {[]Failure{tests(high, &Rerun{Status: Failed, Reading: low})}, []string{"project-tests"}, "Mac when project-tests failed twice: load 3.0/"},
		"a second run without its tests": {[]Failure{tests(high, &Rerun{Status: NotAccepted, Reason: "the rerun skipped TestA", Reading: low})}, []string{"project-tests"}, "Mac overloaded when project-tests failed: load 107.0/"},
		"no time for a second run":       {[]Failure{tests(high, &Rerun{Status: Stopped, Reading: low})}, []string{"project-tests"}, "Mac overloaded when project-tests failed: load 107.0/"},
		"not a test":                     {[]Failure{lint}, []string{"go-quality"}, "Mac when go-quality failed: load 107.0/"},
		"a test and another check":       {[]Failure{lint, tests(high, nil)}, []string{"go-quality", "project-tests"}, "Mac when go-quality failed: load 107.0/"},
		"a test and a skipped one":       {[]Failure{tests(high, nil)}, []string{"web-quality", "project-tests"}, "Mac when project-tests failed: load 107.0/"},
		"a later step of the check":      {[]Failure{tests(high, &Rerun{Status: Passed, Reading: low}), {Check: "project-tests", Step: 2, Tests: true, Reading: low}}, []string{"project-tests"}, "Mac when project-tests failed: load 3.0/"},
	} {
		report := &Report{Start: low, Failures: row.failures}
		got := report.Note(row.failed)
		if !strings.HasPrefix(got, row.want) || strings.ContainsAny(got, "()") {
			t.Errorf("%s: %q", name, got)
		}
		if len(row.failed) > 0 && !strings.HasSuffix(got, "; at start: load 3.0/9.5/8.0") {
			t.Errorf("%s: no load at the start: %q", name, got)
		}
		// The note has to reach the server, whose agent cuts the line at 240.
		if len("CI Scope: FAILED (")+len(got) > 235 {
			t.Errorf("%s: %d characters", name, len(got))
		}
		if job := map[string]any{"report": map[string]any{"summary": "CI Scope: FAILED (" + got + ") — x"}}; core.MacNote(job) != got {
			t.Errorf("%s: ci-scope wait reads %q", name, core.MacNote(job))
		}
	}
}

func TestTheReadingsOfAnUnstableStepSurviveTheCutOfTheAgent(t *testing.T) {
	long := Failure{Named: strings.Repeat("x", NamedLimit), Reading: at(107, Critical), Rerun: &Rerun{Status: Passed, Reading: at(1041, Critical)}}
	got := "11532 tests passed; " + long.Detail()
	if len(got) > DetailLimit || !strings.HasSuffix(got, "x; at load 107.0, memory critical; rerun passed at load 1041.0, memory critical") {
		t.Errorf("%d: %q", len(got), got)
	}
}

func TestANoteStaysWholeBehindALongFailure(t *testing.T) {
	for _, failure := range []string{"short", strings.Repeat("a", 500) + "end", strings.Repeat("ж", 500) + "end", strings.Repeat("𝄞", 500) + "end"} {
		for _, note := range []string{"n", strings.Repeat("n", 130)} {
			got := After(failure, note)
			if len(got) > DetailLimit || !strings.HasSuffix(got, "; "+note) || len(failure) > 5 && (!strings.Contains(got, "end; ") || len(got) < DetailLimit-40) {
				t.Errorf("%d: %q", len(got), got)
			}
		}
	}
	if got := After("short", "n"); got != "short; n" {
		t.Errorf("%q", got)
	}
}
