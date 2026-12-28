// Tests that lines, counts and events are Python's (testdata/python.json, written by its code on main from recorded
// output of each runner and from lines put together at random).
package teststep

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

// goldenRun is one step whose output is a recording, or Lines.
type goldenRun struct {
	Name, Lane string
	Steps      [][2]string // name, runner
	At, Done   int
	Totals     []*int
	Listed     []bool
	Whole      bool
	Lines      []string
	Begin      map[string]any
	Events     [][2]any // the line and what it gave
	Counted    [2]int   // done, skipped
	Total      *int     // of the check, after the step
}

type golden struct {
	Recordings map[string][]string
	Runs       []goldenRun
	Plain      []struct {
		Name    string
		Total   int
		Events  [][2]any
		Counted [2]int
	}
	Lines       [][4]any // the line, its runner, whether SKIPPED is found in it, its summary
	Sequences   []goldenRun
	Ends        [][8]any
	StepKeys    [][4]string
	CommandKeys [][3]any
	Listings    [][2]any
}

func readGolden(t *testing.T) (rows golden) {
	t.Helper()
	data, err := os.ReadFile("testdata/python.json")
	if err == nil {
		err = json.Unmarshal(data, &rows)
	}
	if err != nil || len(rows.Recordings) < 13 || len(rows.Runs) < 91 || len(rows.Plain) < 26 || len(rows.Lines) < 400 ||
		len(rows.Sequences) < 84 || len(rows.Ends) < 180 || len(rows.Listings) < 46 {
		t.Fatalf("incomplete, error %v", err)
	}
	return rows
}

// sent is an event as the agent gets it.
func sent(t *testing.T, event *command.Event) map[string]any {
	t.Helper()
	if event == nil {
		return nil
	}
	var out strings.Builder
	command.Send(command.Spec{Check: "c", Activity: &out}, *event)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(out.String(), "@@activity ")), &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func (g goldenRun) check(t *testing.T, lines []string) {
	t.Helper()
	plan := &Plan{repository: "o/r", lane: g.Lane, done: g.Done}
	for at, one := range g.Steps {
		plan.steps = append(plan.steps, step{name: one[0], runner: one[1], total: g.Totals[at], listed: g.Listed[at], whole: g.Whole})
	}
	counter, begin := plan.Begin(g.At, "/nonexistent")
	if got := sent(t, begin); !reflect.DeepEqual(got, g.Begin) {
		t.Errorf("begins with %v, want %v", got, g.Begin)
	}
	want := g.Events
	for at, line := range lines {
		event := sent(t, counter.Line(line))
		if len(want) > 0 && want[0][0] == float64(at) {
			if !reflect.DeepEqual(event, want[0][1]) {
				t.Fatalf("%q:\n got %v\nwant %v", line, event, want[0][1])
			}
			want = want[1:]
		} else if event != nil {
			t.Fatalf("%q: %v, want nothing", line, event)
		}
	}
	if done, skipped := counter.Tests(); [2]int{done, skipped} != g.Counted || !reflect.DeepEqual(plan.total(), g.Total) {
		t.Errorf("counted %d, %d, total %v; want %v, %v", done, skipped, plan.total(), g.Counted, g.Total)
	}
}

func TestEveryRunnerCountsAsInPython(t *testing.T) {
	t.Parallel()
	rows := readGolden(t)
	for at, row := range rows.Runs {
		t.Run(fmt.Sprint(row.Name, " ", at), func(t *testing.T) { t.Parallel(); row.check(t, rows.Recordings[row.Name]) })
	}
	for name, want := range map[string][2]int{
		"cargo": {6, 2}, "go": {3, 1}, "unittest-v": {6, 2}, "unittest": {6, 1}, "node-spec": {6, 3}, "node-tap": {6, 3},
		"vitest": {4, 2}, "pytest": {6, 2}, "pytest-xdist": {6, 2}, "pytest-plain": {6, 2}, "gradle": {3, 1},
	} { // what the recorded projects really hold
		plan := &Plan{lane: testsLane, steps: []step{{name: "unit", runner: strings.TrimRight(strings.Split(name, "-")[0], " ")}}}
		counter, _ := plan.Begin(0, "/nonexistent")
		for _, line := range rows.Recordings[name] {
			counter.Line(line)
		}
		if done, skipped := counter.Tests(); [2]int{done, skipped} != want {
			t.Errorf("%s: %d, %d, want %v", name, done, skipped, want)
		}
	}
}

func TestLinesInAnyOrderCountAsInPython(t *testing.T) {
	t.Parallel()
	for at, row := range readGolden(t).Sequences {
		t.Run(fmt.Sprint(row.Steps[0][1], " ", at), func(t *testing.T) { t.Parallel(); row.check(t, row.Lines) })
	}
}

func TestThePlainCounterCountsAsInPython(t *testing.T) {
	t.Parallel()
	rows := readGolden(t)
	for _, row := range rows.Plain {
		counter, events := Counter{total: row.Total}, [][2]any(nil)
		for at, line := range rows.Recordings[row.Name] {
			if command.Marker(line) != nil {
				continue
			}
			if event := counter.Line(line); event != nil {
				decoded := sent(t, event)
				delete(decoded, "check")
				delete(decoded, "state")
				events = append(events, [2]any{float64(at), decoded})
			}
		}
		for _, event := range row.Events { // Python has not redacted these yet, and an empty detail is as good as none
			if fields := event[1].(map[string]any); fields["detail"] == "" {
				delete(fields, "detail")
			}
		}
		if len(events)+len(row.Events) > 0 && !reflect.DeepEqual(events, row.Events) || [2]int{counter.done, counter.skipped} != row.Counted {
			t.Errorf("%s of %d: %v, %v\nwant %v, %v", row.Name, row.Total, counter.tally, events, row.Counted, row.Events)
		}
	}
}

// TestPatternsEqualPython covers what RE2 cannot say: the two look-aheads and every \b behind a word.
func TestPatternsEqualPython(t *testing.T) {
	t.Parallel()
	runners, skipped, summaries := map[string]int{}, 0, 0
	for _, row := range readGolden(t).Lines {
		line := row[0].(string)
		runner := runnerOf(line)
		runners[runner]++
		if runner != row[1] {
			t.Errorf("%q: runner %q, want %q", line, runner, row[1])
		}
		if got := skips(line); got != row[2] {
			t.Errorf("%q: skipped %v, want %v", line, got, row[2])
		} else if got {
			skipped++
		}
		var got any
		if name, found := summary(line); name != "" {
			got, summaries = []any{name, float64(found.done), float64(found.skipped)}, summaries+1
		}
		if !reflect.DeepEqual(got, row[3]) {
			t.Errorf("%q: summary %v, want %v", line, got, row[3])
		}
	}
	if len(runners) != 7 || skipped < 30 || summaries < 30 {
		t.Errorf("the lines show too little: runners %v, %d skipped, %d summaries", runners, skipped, summaries)
	}
}
