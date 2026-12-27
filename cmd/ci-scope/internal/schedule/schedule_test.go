// Tests that checks run at once and are reported in order. Nothing is timed: commands wait for each other's files, so a
// run that is not parallel, or ends in another order, never gets there.
package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// events collects "@@activity" lines from many goroutines.
type events struct {
	mu    sync.Mutex
	lines []string
}

func (e *events) Write(line []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lines = append(e.lines, string(line))
	return len(line), nil
}

// of is what was sent for one check.
func (e *events) of(t *testing.T, check string) (found []map[string]any) {
	t.Helper()
	for _, line := range e.lines {
		var event map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "@@activity ")), &event); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		if event["check"] == check {
			delete(event, "check")
			found = append(found, event)
		}
	}
	return found
}

type fakeGate struct {
	id  string
	run func(ctx context.Context, in gate.Input) result.Result
}

func (g fakeGate) ID() string                                           { return g.id }
func (g fakeGate) Run(ctx context.Context, in gate.Input) result.Result { return g.run(ctx, in) }

func sh(script string) checkspec.Command {
	return checkspec.Command{Argv: []string{"/bin/sh", "-c", script}}
}

func check(id string, commands ...checkspec.Command) Check {
	return Check{Spec: checkspec.Spec{ID: id}, Commands: commands}
}

// runner runs in a folder of its own.
func runner(t *testing.T) Runner {
	return Runner{
		Input: gate.Input{Root: t.TempDir()},
		Hold:  func(context.Context, string, int) (string, time.Duration) { return "", 0 },
	}
}

// await is a script that ends when the files are there, or fails after 20 s.
func await(names ...string) string {
	return fmt.Sprintf(`n=0; for f in %s; do while [ ! -e "$f" ]; do n=$((n+1)); [ $n -gt 400 ] && echo "no $f" && exit 3; sleep 0.05; done; done; `,
		strings.Join(names, " "))
}

func TestEveryCheckStartsAtOnce(t *testing.T) {
	t.Parallel()
	r := runner(t)
	r.Gates = gate.Registry{fakeGate{"in-process", func(ctx context.Context, in gate.Input) result.Result {
		// waits for the commands as they wait for it
		found := r.commands(ctx, check("in-process", sh("touch g; "+await("0", "1", "2", "3", "4", "5"))))
		return found
	}}}
	checks := []Check{check("in-process")}
	for at := range 6 {
		one := check(fmt.Sprint("check-", at), sh(fmt.Sprintf("touch %d; ", at)+await("0", "1", "2", "3", "4", "5", "g")))
		one.Spec.Full = at >= 4
		checks = append(checks, one)
	}
	for _, found := range r.Start(t.Context(), checks) {
		if found.Status != result.Passed {
			t.Errorf("%s: %s %s", found.ID, found.Status, found.Detail)
		}
	}
}

func TestResultsHaveTheOrderOfTheChecksWhicheverEndsFirst(t *testing.T) {
	t.Parallel()
	const count = 5
	outcome := func(at int) string { return fmt.Sprintf("touch ended%d; echo output %d; exit %d", at, at, at%2*7) }
	var lines []string
	for name, after := range map[string]func(at int) string{
		"first to last": func(at int) string { return await(fmt.Sprint("ended", at-1)) },
		"last to first": func(at int) string { return await(fmt.Sprint("ended", at+1)) },
	} {
		r := runner(t)
		for _, edge := range []string{"ended-1", fmt.Sprint("ended", count)} {
			if err := os.WriteFile(filepath.Join(r.Input.Root, edge), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var checks []Check
		for at := range count {
			checks = append(checks, check(fmt.Sprint("check-", at), sh(after(at)+outcome(at))))
		}
		results := r.Start(t.Context(), checks)
		for at, found := range results {
			if found.ID != checks[at].Spec.ID || (found.Status == result.Failed) != (at%2 == 1) {
				t.Errorf("%s: place %d has %+v", name, at, found)
			}
		}
		lines = append(lines, result.VerdictLine(results)+"\n"+result.JSONLine(results, 1))
	}
	if lines[0] != lines[1] {
		t.Errorf("the output depends on who ends first:\n%s\n%s", lines[0], lines[1])
	}
}

func TestTheFirstFailingCommandEndsItsCheckAndNoOther(t *testing.T) {
	t.Parallel()
	r := runner(t)
	results := r.Start(t.Context(), []Check{
		check("fails", sh("touch one"), sh("[ -e one ] && echo broken && exit 4"), sh("touch three")),
		check("goes-on", sh(await("one")+"sleep 0.2"), sh("touch last")),
	})
	if results[0].Status != result.Failed || results[0].Detail != "broken" || results[1].Status != result.Passed {
		t.Errorf("results %+v", results)
	}
	for name, want := range map[string]bool{"three": false, "last": true} {
		if _, err := os.Stat(filepath.Join(r.Input.Root, name)); (err == nil) != want {
			t.Errorf("the command that makes %s ran: %v, want %v", name, err == nil, want)
		}
	}
}

func TestAHeavyCommandIsHeldBeforeItStarts(t *testing.T) {
	t.Parallel()
	r := runner(t)
	var held []string
	r.Hold = func(_ context.Context, id string, index int) (string, time.Duration) {
		_, light := os.Stat(filepath.Join(r.Input.Root, "light"))
		_, heavy := os.Stat(filepath.Join(r.Input.Root, "heavy"))
		held = append(held, fmt.Sprint(id, " ", index, " after light: ", light == nil, " after heavy: ", heavy == nil))
		return "", 0
	}
	heavy := sh("touch heavy")
	heavy.Heavy = true
	r.Start(t.Context(), []Check{check("build", sh("touch light"), heavy, sh("true"))})
	if want := []string{"build 2 after light: true after heavy: false"}; !slices.Equal(held, want) {
		t.Errorf("held %q, want %q", held, want)
	}
}

func TestResultOfOneCheck(t *testing.T) {
	t.Parallel()
	const finding = "echo 'Makefile:3  high  todo-comment  found'; exit "
	tests := check("project-tests", sh("true"))
	tests.Spec.Steps = []checkspec.Step{{Name: "tests"}}
	for name, row := range map[string]struct {
		check Check
		want  result.Result
	}{
		"passed":                      {check("rust-quality", sh("echo fine")), result.Result{Status: result.Passed}},
		"tests nobody counted":        {tests, result.Result{Status: result.Passed, Detail: result.CountUnknown}},
		"nothing to run":              {check("go-quality", checkspec.Command{Argv: []string{"python3", "-c", "", "--ci-scope-skipped", "no go.mod"}}), result.Result{Status: result.Skipped, Detail: "no go.mod"}},
		"no command":                  {check("odd"), result.Result{Status: result.Failed, Detail: "no command to run"}},
		"a gate's findings":           {check("test-protection", sh(finding+"1")), result.Result{Status: result.Failed, Detail: "Makefile:3 todo-comment: found"}},
		"an error of the gate itself": {check("test-protection", sh(finding+"2")), result.Result{Status: result.Failed, Detail: "Makefile:3  high  todo-comment  found", Unstructured: true, Excerpt: "Makefile:3  high  todo-comment  found"}},
		"not a gate of ours":          {check("rust-quality", sh(finding+"1")), result.Result{Status: result.Failed, Detail: "Makefile:3  high  todo-comment  found", Unstructured: true, Excerpt: "Makefile:3  high  todo-comment  found"}},
	} {
		row.want.ID = row.check.Spec.ID
		if got := runner(t).Start(t.Context(), []Check{row.check})[0]; got != row.want {
			t.Errorf("%s: %+v, want %+v", name, got, row.want)
		}
	}
}

func TestACommandGetsItsVariablesAndTheProjectsFolder(t *testing.T) {
	t.Parallel()
	r := runner(t)
	command := sh(`echo "$CI_SCOPE_BASE_SHA" > base`)
	command.Extra = []string{"CI_SCOPE_BASE_SHA=abc"}
	r.Start(t.Context(), []Check{check("project-tests", command)})
	if text, err := os.ReadFile(filepath.Join(r.Input.Root, "base")); err != nil || string(text) != "abc\n" {
		t.Errorf("%q, error %v", text, err)
	}
}

func TestAGateThatPanicsFailsAloneAndEveryEventNamesItsCheck(t *testing.T) {
	t.Parallel()
	r, sent := runner(t), &events{}
	r.Activity = sent
	r.Gates = gate.Registry{
		fakeGate{"panics", func(context.Context, gate.Input) result.Result { panic("index out of range") }},
		fakeGate{"works", func(_ context.Context, in gate.Input) result.Result {
			in.Activity(map[string]any{"step": "reading", "check": "another", "state": "passed", "more": 1})
			in.Activity(map[string]any{"step": func() {}}) // no text
			return result.Result{ID: "works", Status: result.Passed}
		}},
	}
	results := r.Start(t.Context(), []Check{check("panics"), check("works"), check("shell", sh("sleep 0.1"), sh("exit 5"))})
	want := []result.Result{
		{ID: "panics", Status: result.Failed, Detail: "the gate crashed: index out of range"},
		{ID: "works", Status: result.Passed},
		{ID: "shell", Status: result.Failed, Unstructured: true},
	}
	if !slices.Equal(results, want) {
		t.Errorf("results %+v", results)
	}
	for id, want := range map[string][]map[string]any{
		"panics": {{"state": "running"}, {"state": "failed"}},
		"works":  {{"state": "running"}, {"state": "running", "step": "reading"}, {"state": "passed"}},
		"shell":  {{"state": "running", "step": "sleep 1/2"}, {"state": "running", "step": "exit 2/2"}, {"state": "failed"}},
	} {
		if got := sent.of(t, id); !reflect.DeepEqual(got, want) {
			t.Errorf("events of %s: %v, want %v", id, got, want)
		}
	}
	if len(sent.lines) != 8 {
		t.Errorf("%d events: %q", len(sent.lines), sent.lines)
	}
}
