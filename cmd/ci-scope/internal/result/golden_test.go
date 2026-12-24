// Compares the result item, verdict line, JSON line and exit code with those of the Python run path, byte for byte.
package result

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// goldenRow is one row of testdata/golden.json, which a throwaway script wrote with the Python code of main.
type goldenRow struct {
	Name  string
	Check *struct {
		Outcome      int
		Output, Gate string
		Tests        [3]int
	}
	Results        []Result
	Verdict, JSON  string
	ConfigVersion  int
	Exit, HookExit int
}

func readTable(t *testing.T, path string, rows any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, rows); err != nil {
		t.Fatal(err)
	}
}

// TestDigestEqualsPython has chosen and random outputs, answered by the same Python code.
func TestDigestEqualsPython(t *testing.T) {
	t.Parallel()
	var rows []struct{ Gate, Output, JSON string }
	readTable(t, "testdata/digests.json", &rows)
	if len(rows) < 280 {
		t.Fatalf("only %d rows", len(rows))
	}
	for _, row := range rows {
		if got := JSONLine([]Result{CheckResult("check", 1, row.Output, TestCount{}, row.Gate)}, 1); got != row.JSON {
			t.Errorf("gate %q, output %q\n got %s\nwant %s", row.Gate, row.Output, got, row.JSON)
		}
	}
}

func TestOutputEqualsPython(t *testing.T) {
	t.Parallel()
	var rows []goldenRow
	readTable(t, "testdata/golden.json", &rows)
	if len(rows) < 80 {
		t.Fatalf("only %d rows", len(rows))
	}
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			if check := row.Check; check != nil {
				tests := TestCount{Done: check.Tests[0], Expected: check.Tests[1], Skipped: check.Tests[2]}
				got := []Result{CheckResult("check", check.Outcome, check.Output, tests, check.Gate)}
				if !slices.Equal(got, row.Results) {
					t.Errorf("result\n got %+v\nwant %+v", got, row.Results)
				}
			}
			if got := VerdictLine(row.Results); got != row.Verdict {
				t.Errorf("verdict\n got %q\nwant %q", got, row.Verdict)
			}
			if got := JSONLine(row.Results, row.ConfigVersion); got != row.JSON {
				t.Errorf("JSON\n got %q\nwant %q", got, row.JSON)
			}
			if got, hook := ExitCode(row.Results, false), ExitCode(row.Results, true); got != row.Exit || hook != row.HookExit {
				t.Errorf("exit %d, in a hook %d; want %d and %d", got, hook, row.Exit, row.HookExit)
			}
		})
	}
}
