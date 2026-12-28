// Tests the two \b that RE2 has only for ASCII, in the lines that a typed step reads itself. The numbers are Python's.
package teststep

import "testing"

func TestSkippedTestsOfAVitestFile(t *testing.T) {
	t.Parallel()
	for parts, want := range map[string]int{
		"(3 tests | 2 skipped)":                     2,
		"(3 tests | 1 todo)":                        1,
		"(9 tests | 1 failed | 2 skipped | 3 todo)": 5,
		"(3 tests | 2 skipped_x)":                   0,
		"(3 tests | 1 todos)":                       0,
		"(3 tests | 2 skippedé)":                    0,
		"(3 tests | 1 todo2)":                       0,
		"(3 tests | 12 skipped | 1 failed)":         12,
		"(3 tests | 1 failed)":                      0,
		"(3 tests | 4 todo | 5 skippedx)":           4,
		"(1 test)":                                  0,
		"(3 tests | 1 passed | 1 skipped)":          1,
	} {
		counter := stepping(vitest, nil, false, 0)
		counter.Line(" ✓ a.test.ts " + parts)
		if counter.done == 0 || counter.skipped != want {
			t.Errorf("%s: %+v, want %d skipped", parts, counter.tally, want)
		}
	}
}

func TestSkippedTestsOfAUnittestRun(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]int{
		"OK (skipped=2)":                 2,
		"FAILED (failures=1, skipped=3)": 3,
		"FAILED (failures=1, errors=2, skipped=4, expected failures=1)": 4,
		"OK (xskipped=2)":            0,
		"OK (_skipped=2)":            0,
		"OK (éskipped=2)":            0,
		"OK (2skipped=5)":            0,
		"OK (skipped=2, xskipped=7)": 2,
		"OK (skipped=2, skipped=7)":  7,
		"OK (expected failures=1)":   0,
		"OK":                         0,
		"ok (skipped=2)":             0,
		"OK (-skipped=12)":           12,
		"NOT OK (skipped=2)":         0,
	} {
		counter := stepping(unittest, nil, false, 0)
		counter.Line("Ran 50 tests in 0.001s")
		counter.Line(line)
		if counter.tally != (tally{50, want}) {
			t.Errorf("%s: %+v, want %d skipped", line, counter.tally, want)
		}
	}
}

// TestTwoVitestRunsInOneStep: the summary of each run replaces the files of that run alone.
func TestTwoVitestRunsInOneStep(t *testing.T) {
	t.Parallel()
	counter := stepping(vitest, nil, false, 0)
	for _, line := range []string{
		" ✓ a.test.ts (3 tests | 1 skipped) 30ms", "      Tests  2 passed | 1 skipped (3)",
		" ✓ b.test.ts (5 tests | 2 skipped) 30ms", "      Tests  3 passed | 2 skipped (5)",
	} {
		counter.Line(line)
	}
	if counter.tally != (tally{8, 3}) {
		t.Errorf("%+v", counter.tally)
	}
}
