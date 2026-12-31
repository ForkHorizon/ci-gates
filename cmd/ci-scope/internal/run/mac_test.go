// Tests what a run says of the Mac: to people, in the JSON line, and in the one line that reaches the server.
package run

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/hold"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

// under runs the program on a Mac with these loads on 10 cores: at the start, then at each reading.
func (w *world) under(loads []float64, args ...string) (code int, stdout, stderr string) {
	var out, errOut strings.Builder
	var mu sync.Mutex
	first := make(chan struct{})
	begun := sync.OnceFunc(func() { close(first) })
	read := func(context.Context) machine.Reading {
		mu.Lock()
		defer mu.Unlock()
		defer begun()
		load := loads[0]
		if len(loads) > 1 {
			loads = loads[1:]
		}
		return machine.Reading{Load: &machine.Load{load, 9, 8}, Cores: 10, Memory: machine.Normal,
			Swap: &machine.Swap{Used: 1 << 29, Total: 2 << 30}, Display: machine.On, Screen: machine.Unlocked}
	}
	p := program{stdin: strings.NewReader(""), stdout: &out, stderr: &errOut, gates: w.gates, copy: w.copy, hold: hold.Wait,
		totals: &teststep.Totals{}, keep: kept.write, save: func(*timings.Recorder, timings.Run, []timings.Entry) error { return nil },
		reading: func(ctx context.Context) *machine.Log {
			log := machine.NewLog(ctx, read)
			<-first // the start is read beside the run
			return log
		}}
	code = p.main(context.Background(), append([]string{"--root", w.root}, args...))
	return code, out.String(), errOut.String()
}

const flaky = `echo run >> "$W/runs"; [ $(wc -l < "$W/runs") -gt 1 ] || { echo '--- FAIL: TestB (0s)'; exit 1; }; echo '--- PASS: TestB (0s)'`

const macNow = "/9.0/8.0 on 10 cores, memory normal, swap 0.5/2.0 GB, display on, unlocked"

func TestTheVerdictOfAPullRequestRunHasTheReadings(t *testing.T) {
	for name, row := range map[string]struct {
		tests string
		loads []float64
		code  int
		want  string // how the output begins
	}{
		"passed":                 {"true", []float64{4}, 0, "CI Scope: PASSED (Mac at start: load 4.0" + macNow + ") — "},
		"quiet failure":          {flaky, []float64{4, 5}, 1, "CI Scope: FAILED (Mac when project-tests failed: load 5.0" + macNow + "; at start: load 4.0/9.0/8.0) — project-tests: "},
		"passed the second time": {flaky, []float64{4, 107, 41}, 0, "CI Scope: PASSED (1 unstable under load; Mac at start: load 4.0" + macNow + ") — "},
		"failed twice":           {"echo '--- FAIL: TestA (0s)'; exit 1", []float64{4, 107, 88}, 1, "CI Scope: FAILED (Mac overloaded when project-tests failed twice: load 88.0" + macNow + "; at start: load 4.0/9.0/8.0) — project-tests: "},
	} {
		w := newWorld(t)
		t.Setenv("CI_SCOPE_DISPOSABLE_CHECKOUT", "1")
		cache := newCache(t)
		w.lanes(row.tests, false)
		tests := w.config["lanes"].(map[string]any)["tests"].(map[string]any)
		tests["steps"] = []any{map[string]any{"name": "unit", "runner": "go", "command": row.tests}}
		code, stdout, stderr := w.under(row.loads, append(pullRequest("--json"), "--head", w.git("rev-parse", "HEAD"))...)
		if code != row.code || !strings.HasPrefix(stdout, row.want) || strings.Contains(stderr, "Mac ") {
			t.Errorf("%s: exit %d, %s%s", name, code, stdout, stderr)
		}
		_, line, _ := strings.Cut(stdout, "\n")
		var answer struct {
			Machine *machine.Report `json:"machine"`
		}
		if err := json.Unmarshal([]byte(line), &answer); err != nil || answer.Machine == nil || answer.Machine.Start.Load[0] != 4 || answer.Machine.End.Load == nil {
			t.Errorf("%s: %v in %s", name, err, line)
		}
		_, files := keptIn(t, cache)
		if _, text := only(t, files); name == "failed twice" && !strings.Contains(text, "== project-tests:1 exit 1\n--- FAIL: TestA (0s)\n== project-tests:1 rerun exit 1\n--- FAIL: TestA (0s)\n") {
			t.Errorf("%s: kept %q", name, text)
		}
	}
}

func TestALocalRunTellsTheReadingsAboveItsVerdict(t *testing.T) {
	w := newWorld(t)
	w.gates[0] = fakeGate{"protected-files", func(gate.Input) result.Result {
		return result.Result{ID: "protected-files", Status: result.Failed, Detail: "modified a"}
	}}
	code, stdout, stderr := w.under([]float64{4, 5, 6}, "--tier", "commit")
	want := "Mac at start: load 4.0" + macNow + "\nMac when protected-files failed: load 5.0" + macNow + "\nMac at the end: load 6.0" + macNow + "\n"
	if code != 1 || stderr != want || !strings.HasPrefix(stdout, failed+"protected-files: ") {
		t.Errorf("exit %d, %q, stderr %q", code, stdout, stderr)
	}
}

func TestOnlyADeclaredCheckoutMayRunATestTwice(t *testing.T) {
	for value, want := range map[string]bool{"1": true, "": false, "0": false, "true": false, "1 ": false} {
		t.Setenv("CI_SCOPE_DISPOSABLE_CHECKOUT", value)
		if got := cleaner(t.Context(), Options{}, checkout{}) != nil; got != want {
			t.Errorf("%q: %v", value, got)
		}
	}
}
