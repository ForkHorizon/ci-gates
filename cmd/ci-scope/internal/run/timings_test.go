// The timings of whole runs: the last key of the JSON line and the local runs file.
package run

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/hold"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

// A test that runs Main sets only HOME: without this it would write to the cache of whoever runs the tests.
func init() {
	if err := os.Unsetenv("XDG_CACHE_HOME"); err != nil {
		panic(err)
	}
}

var agent = []string{"--event", "pull_request", "--base", "HEAD", "--head", "HEAD"}

// saving runs the program as Main does, which also saves the run; in the other tests nothing is saved.
func (w *world) saving(args ...string) (code int, stdout, stderr string) {
	var out, errOut strings.Builder
	p := program{stdin: strings.NewReader(""), stdout: &out, stderr: &errOut, gates: w.gates, copy: w.copy, hold: hold.Wait, save: (*timings.Recorder).Save}
	code = p.main(context.Background(), append([]string{"--root", w.root}, args...))
	return code, out.String(), errOut.String()
}

// runsOf are the runs in a cache folder, nil without a file.
func runsOf(t *testing.T, cache string) (runs []timings.Run) {
	t.Helper()
	files, err := filepath.Glob(cache + "/ci-scope/timings/runs/*.json")
	if err != nil || len(files) > 1 {
		t.Fatalf("files %q, error %v", files, err)
	}
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(text, &runs)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return runs
}

func newCache(t *testing.T) string {
	t.Helper()
	cache := filepath.Join(t.TempDir(), "ca\nche") // an error that names it still takes one line
	t.Setenv("XDG_CACHE_HOME", cache)
	return cache
}

// timesFit checks the times of a run whose protected-files gate takes 50 ms and which has a legacy-gates item.
func timesFit(t *testing.T, entries []timings.Entry) {
	t.Helper()
	checks := map[string]timings.Entry{}
	first := int64(1 << 40)
	for _, entry := range entries {
		if entry.Series == "check" {
			checks[entry.Name], first = entry, min(first, entry.StartMs)
		}
		if entry.StartMs+entry.DurationMs > entries[0].DurationMs+1 { // each is rounded down
			t.Errorf("%+v ends after the run, %+v", entry, entries[0])
		}
	}
	if before, legacy := checks["protected-files"], checks["legacy-gates"]; before.DurationMs < 50 || legacy.StartMs < before.StartMs+50 {
		t.Errorf("legacy-gates %+v has the time of %+v", legacy, before)
	}
	if entries[1].DurationMs != first {
		t.Errorf("first-check %+v, but the first check starts at %d", entries[1], first)
	}
}

func TestTheJSONLineEndsWithTheTimings(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	w.lanes("echo secret-output; exit 3", true)
	w.write(".github/workflows/ci.yml", "")
	w.answers[approvedRoute] = refusing(http.StatusTeapot, "")
	w.goGate("protected-files", func(gate.Input) result.Result {
		time.Sleep(50 * time.Millisecond)
		return result.Result{ID: "protected-files", Status: result.Passed}
	})
	for _, args := range [][]string{agent, {"--hook"}} {
		code, stdout, stderr := w.saving(append(args, "--json")...)
		line := strings.TrimSuffix(stdout[strings.Index(stdout, "\n")+1:], "\n")
		_, last, found := strings.Cut(line, `], "configVersion": 7, "timings": {"v":1,"entries":[`)
		if code != 1 || stderr != "" || !found || !strings.HasSuffix(last, `}]}}`) || strings.Contains(last, "secret") {
			t.Fatalf("%q: exit %d, stderr %q, %s", args, code, stderr, stdout)
		}
		var answer struct {
			Timings struct{ Entries []timings.Entry }
		}
		if err := json.Unmarshal([]byte(line), &answer); err != nil {
			t.Fatal(err)
		}
		entries, names := answer.Timings.Entries, []string{}
		for _, entry := range entries {
			names = append(names, entry.Series+" "+entry.Name+" "+entry.Status)
		}
		timesFit(t, entries)
		slices.Sort(names)
		if want := []string{
			"check code-linter passed", "check duplicate-blocks passed", "check file-roles passed", "check forbidden-constructs passed",
			"check legacy-gates failed", "check project-tests failed", "check protected-files passed",
			"command code-linter:1 ok", "command project-tests:1 failed",
			"request baseline ok", "request config ok", "request test-approved error",
			"run first-check ok", "run total ok",
		}; !slices.Equal(names, want) {
			t.Errorf("entries %q\nwant %q", names, want)
		}
		runs := runsOf(t, cache)
		if args[0] != "--hook" {
			if _, err := os.Stat(cache); err == nil {
				t.Error("a run of the agent made the cache folder")
			}
		} else if len(runs) != 1 || !slices.Equal(runs[0].Entries, entries) {
			t.Errorf("saved %+v, printed %+v", runs, entries)
		}
	}
}

func TestALocalRunIsSavedAsItEnded(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	w.saving("--tier", "commit")
	w.gates[0] = fakeGate{"protected-files", func(gate.Input) result.Result {
		return result.Result{ID: "protected-files", Status: result.Failed}
	}}
	w.saving("--hook", "--tier", "commit") // left to the owner: exit 0
	w.saving()
	runs := runsOf(t, cache)
	if len(runs) != 3 {
		t.Fatalf("runs %+v", runs)
	}
	for at, want := range []timings.Run{{Tier: "commit", State: "PASSED"}, {Tier: "commit", State: "FAILED"}, {Tier: "push", Exit: 1, State: "FAILED"}} {
		got := runs[at]
		if got.Tier != want.Tier || got.Exit != want.Exit || got.State != want.State || got.Repository != "ForkHorizon/Example" || got.V != 1 || got.At == 0 {
			t.Errorf("run %d: %+v, want %+v", at, got, want)
		}
	}
}

func TestTimingsThatCannotBeSavedChangeNothing(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	if err := os.Mkdir(cache, 0o500); err != nil {
		t.Fatal(err)
	}
	for code, script := range []string{"", "exit 1"} {
		w.gate("code-linter", script)
		_, want, _ := w.saving(append(agent, "--tier", "commit")...) // saves nothing
		got, stdout, stderr := w.saving("--tier", "commit")
		if got != code || stdout != want || !regexp.MustCompile(`^CI Scope: timings not saved: [^\n]*permission denied\n$`).MatchString(stderr) {
			t.Errorf("exit %d, stdout %q, want %q, stderr %q", got, stdout, want, stderr)
		}
	}
}

func TestARunThatStopsEarlySavesNothing(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	for name, answer := range map[string]func(http.ResponseWriter){
		"not registered": refusing(http.StatusNotFound, "{}"),
		"server down":    refusing(http.StatusInternalServerError, ""),
		"broken config":  refusing(http.StatusOK, "{}"),
	} {
		w.answers[configRoute] = answer
		for _, args := range [][]string{{"--hook"}, nil} {
			code, stdout, stderr := w.saving(args...)
			if strings.Contains(stdout+stderr, "timings") || code == 1 || runsOf(t, cache) != nil {
				t.Errorf("%s, %q: exit %d, stdout %q, stderr %q", name, args, code, stdout, stderr)
			}
		}
	}
}

func TestTheRealProgramSavesTheRun(t *testing.T) {
	w := newWorld(t)
	if err := os.Mkdir(w.folder+"/.ci-scope", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(w.copy, w.folder+"/.ci-scope/gates"); err != nil {
		t.Fatal(err)
	}
	run := exec.Command(os.Args[0])
	run.Env = append(os.Environ(), mainHelper+"="+w.folder, "HOME="+w.folder, "XDG_CACHE_HOME=")
	output, err := run.CombinedOutput()
	if runs := runsOf(t, w.folder+"/.cache"); err != nil || len(runs) != 1 || runs[0].Tier != "push" {
		t.Errorf("error %v, runs %+v, %s", err, runs, output)
	}
}
