// Tests a whole plan of steps against Python's (testdata/steps.json, written by its code on main with the same programs in
// place of the runners), and what listing its tests means for a check.
package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

type goldenSteps struct {
	Tools map[string]string // a program and its script
	Plans []goldenPlan
}

type goldenPlan struct {
	Name, Check    string
	Steps          [][3]string // name, runner, command
	Known, Left    map[string]*int
	Events         []map[string]any
	Status, Detail string
}

func readSteps(t *testing.T) (rows goldenSteps) {
	t.Helper()
	data, err := os.ReadFile("testdata/steps.json")
	if err == nil {
		err = json.Unmarshal(data, &rows)
	}
	if err != nil || len(rows.Tools) != 5 || len(rows.Plans) != 5 {
		t.Fatalf("incomplete, error %v", err)
	}
	return rows
}

// tools puts programs into the folder bin of the project.
func tools(t *testing.T, root string, scripts map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(root, "bin", name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAPlanOfStepsIsPythons(t *testing.T) {
	rows := readSteps(t)
	for _, row := range rows.Plans {
		t.Run(row.Name, func(t *testing.T) {
			r, sent := counting(t), &events{}
			r.Activity = sent
			tools(t, r.Input.Root, rows.Tools)
			lane := "tests"
			one := check(row.Check)
			for _, step := range row.Steps {
				one.Commands = append(one.Commands, sh(step[2]))
				if row.Check == "project-tests" {
					one.Spec.Steps = append(one.Spec.Steps, checkspec.Step{Name: step[0], Runner: step[1], Command: step[2]})
				} else {
					lane = row.Check
				}
			}
			for name, count := range row.Known {
				r.Totals.Remember(teststep.StepKey("o/r", lane, name), *count)
			}
			found := r.Run(t.Context(), one)
			if found.Status != row.Status || found.Detail != row.Detail {
				t.Errorf("%s %q, want %s %q", found.Status, found.Detail, row.Status, row.Detail)
			}
			for _, event := range row.Events {
				delete(event, "check")
			}
			got := sent.of(t, row.Check)
			if got = newest(got[:len(got)-1]); !reflect.DeepEqual(got, row.Events) { // the last one is the check's end
				t.Errorf("events:\n got %v\nwant %v", got, row.Events)
			}
			for name, want := range row.Left {
				if left := r.Totals.Count(teststep.StepKey("o/r", lane, name)); !reflect.DeepEqual(left, want) {
					t.Errorf("%s: remembered %v, want %v", name, left, want)
				}
			}
		})
	}
}

const listsTwo = `case "$*" in *--list) echo '2 tests, 0 benchmarks';; *) echo 'test a ... ok'; echo 'test b ... ok';; esac`

func TestEveryListingIsAnEntry(t *testing.T) {
	r := counting(t)
	r.Activity, r.Timings = &events{}, timings.New(time.Now)
	tools(t, r.Input.Root, map[string]string{"cargo": listsTwo, "swift": `[ "$2" ] && sleep 0.3 && exit 1; echo ran`, "go": "echo '{}'"})
	const path = "export PATH=bin:/usr/bin:/bin; "
	got := r.Run(t.Context(), tested("cargo: "+path+"cargo test", "node: true", "swift: "+path+"swift test", "go: "+path+"go test"))
	if got.Status != result.Passed || got.Detail != "2 tests passed" { // a step runs, whatever became of its listing
		t.Errorf("%+v", got)
	}
	var names []string
	var ended int64
	for _, entry := range r.Timings.Finish() {
		if entry.Series != timings.Listing && entry.Series != timings.Command {
			continue
		}
		names = append(names, entry.Series+" "+entry.Name+" "+entry.Status)
		if entry.Status == "failed" && entry.DurationMs < 300 {
			t.Errorf("the listing that sleeps took %d ms", entry.DurationMs)
		}
		if entry.StartMs < ended-1 { // rounding
			t.Errorf("%s starts before the one before it ended", entry.Name)
		}
		ended = entry.StartMs + entry.DurationMs
	}
	slices.Sort(names)
	want := []string{"command project-tests:1 ok", "command project-tests:2 ok", "command project-tests:3 ok", "command project-tests:4 ok",
		"listing project-tests:1 listed", "listing project-tests:3 failed", "listing project-tests:4 none"}
	if !slices.Equal(names, want) {
		t.Errorf("%q\nwant %q", names, want)
	}
}

// TestAHeavyStepIsHeldBeforeItsListing: the listing builds the tests.
func TestAHeavyStepIsHeldBeforeItsListing(t *testing.T) {
	r := counting(t)
	r.Activity = &events{}
	tools(t, r.Input.Root, map[string]string{"cargo": "touch started; " + listsTwo})
	held := 0
	r.Hold = func(context.Context, string, int) (string, time.Duration) {
		held++
		if _, err := os.Stat(filepath.Join(r.Input.Root, "started")); err == nil {
			t.Error("the listing had started")
		}
		return "", 0
	}
	one := tested("cargo: export PATH=bin:/usr/bin:/bin; cargo test")
	one.Commands[0].Heavy = true
	if r.Run(t.Context(), one); held != 1 {
		t.Errorf("held %d times", held)
	}
}

// TestListingsOfChecksRunAtOnce: each listing ends only when the other one has begun.
func TestListingsOfChecksRunAtOnce(t *testing.T) {
	r := counting(t)
	r.Activity = &events{}
	tools(t, r.Input.Root, map[string]string{"cargo": `case "$*" in *--list) touch "$2"; ` + await("one", "two") + `;; esac; ` + listsTwo})
	const path = "export PATH=bin:/usr/bin:/bin; cargo test "
	for _, got := range r.Start(t.Context(), []Check{check("a", sh(path+"one")), check("b", sh(path+"two"))}) {
		if got.Detail != "2 tests passed" {
			t.Errorf("%+v", got)
		}
	}
	for _, id := range []string{"a", "b"} {
		sent := newest(r.Activity.(*events).of(t, id))
		counted := slices.DeleteFunc(slices.Clone(sent), func(event map[string]any) bool { return event["total"] != 2.0 })
		if len(counted) != 1 || counted[0]["current"] != 2.0 { // a listing that waited in vain gives no total
			t.Errorf("%s: %v", id, sent)
		}
	}
}

func TestAnEarlierStepInstallsWhatAListingNeeds(t *testing.T) {
	r := counting(t)
	r.Activity = &events{}
	tools(t, r.Input.Root, nil)
	install := "other: printf '#!/bin/sh\\necho P.A/one\\n' > bin/swift; chmod +x bin/swift"
	r.Run(t.Context(), tested(install, "swift: export PATH=bin:/usr/bin:/bin; swift test"))
	if sent := fmt.Sprint(r.Activity.(*events).lines); !strings.Contains(sent, `"total":1,`) {
		t.Error(sent)
	}
}

func TestARedRunRaisesARememberedTotalAndNeverLowersIt(t *testing.T) {
	r := counting(t)
	for _, row := range []struct{ script, want string }{
		{"echo 'test a ... ok'; echo 'test b ... ok'", "2"}, {"echo 'test a ... ok'; exit 1", "2"}, {"exit 101", "2"},
		{"echo 'test a ... ok'; echo 'test b ... ok'; echo 'test c ... FAILED'; exit 1", "3"}, {"echo 'test a ... ok'", "1"},
	} {
		r.Run(t.Context(), tested("other: "+row.script))
		if got := r.Totals.Count(teststep.StepKey("o/r", "tests", "step 1")); got == nil || fmt.Sprint(*got) != row.want {
			t.Errorf("after %q: %v, want %s", row.script, got, row.want)
		}
	}
}

// newest is sent without each count that the next event only raises: a look at the output that comes between two of its
// lines rightly sends one more.
func newest(sent []map[string]any) (kept []map[string]any) {
	for _, event := range sent {
		if last := len(kept) - 1; last >= 0 && onlyRaises(event, kept[last]) {
			kept = kept[:last]
		}
		kept = append(kept, event)
	}
	return kept
}

func onlyRaises(event, earlier map[string]any) bool {
	now, counts := event["current"].(float64)
	before, counted := earlier["current"].(float64)
	if !counts || !counted || now <= before {
		return false
	}
	raised := maps.Clone(earlier)
	raised["current"] = now
	return reflect.DeepEqual(raised, event)
}
