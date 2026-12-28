// Tests how a step's command is cut for its listing, against Python's answers (testdata/listing.json, written by its code on
// main).
package teststep

import (
	"encoding/json"
	"os"
	"testing"
)

type goldenListings struct {
	Scripts []listingRow
	Counts  []countRow
}

// listingRow is a step's command and what lists it.
type listingRow struct {
	runner, command string
	script          *string // nil: it is not listable
	whole           bool
}

func (r *listingRow) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &[]any{&r.runner, &r.command, &r.script, &r.whole})
}

func readListings(t *testing.T) (rows goldenListings) {
	t.Helper()
	data, err := os.ReadFile("testdata/listing.json")
	if err == nil {
		err = json.Unmarshal(data, &rows)
	}
	if err != nil || len(rows.Scripts) < 460 || len(rows.Counts) < 50 {
		t.Fatalf("incomplete, error %v", err)
	}
	return rows
}

func TestAStepIsCutAsInPython(t *testing.T) {
	t.Parallel()
	listed := map[string]int{}
	for _, row := range readListings(t).Scripts {
		want := ""
		if row.script != nil {
			want = *row.script
			listed[row.runner]++
		}
		if got := listingScript(row.runner, row.command, "/t/o ut.json"); got != want {
			t.Errorf("%s %q:\n got %q\nwant %q", row.runner, row.command, got, want)
		}
		if got := wholeStep(row.runner, row.command); got != row.whole {
			t.Errorf("%s %q: whole step %v", row.runner, row.command, got)
		}
	}
	if len(listed) != 7 {
		t.Errorf("listed: %v", listed)
	}
}

// TestPytestsTotalIsTheStepsOnlyWhenItIsAlone: a step that runs pytest twice, or another runner too, keeps its own total.
func TestPytestsTotalIsTheStepsOnlyWhenItIsAlone(t *testing.T) {
	t.Parallel()
	for script, want := range map[string]int{
		"python3 -m pytest tests": 200, "pytest tests/unit && pytest tests/integration": 40, "pytest && cargo test": 40, "(cd a && pytest)": 200,
	} {
		plan, _, _ := lane(t, "other", script, nil)
		counter, _ := plan.Begin(0, "")
		counter.Line(`::ci-scope-progress:: {"step": "pytest", "current": 0, "total": 200}`)
		if got := *plan.steps[0].total; got != want {
			t.Errorf("%s: %d, want %d", script, got, want)
		}
	}
}

func TestACommandAsOneScript(t *testing.T) {
	t.Parallel()
	for want, argv := range map[string][]string{
		"a && b": {"/bin/sh", "-c", "a && b"}, "a; b": {"sh", "-c", "a; b"},
		"bash -c 'a; b'": {"bash", "-c", "a; b"}, "sh -c a b": {"sh", "-c", "a", "b"}, "cargo test '' 'a b'": {"cargo", "test", "", "a b"},
	} {
		if got := shellText(argv); got != want {
			t.Errorf("%q: %q, want %q", argv, got, want)
		}
	}
}
