// Tests what recorded outputs of every runner name, and which second run shows that the failed tests can pass.
package teststep

import (
	"strings"
	"testing"
)

// printed is the counter of a step that printed this. Its runner is not told, as for an npm script.
func printed(output string) *StepCounter {
	counter := newStepCounter(&Plan{steps: []step{{runner: "other"}}, totals: &Totals{}}, "")
	for line := range strings.SplitSeq(output, "\n") {
		counter.Line(line)
	}
	return counter
}

func namesOf(output string) *Names { return printed(output).Names() }

// recorded has the output of a run that fails, of one that passes, and of one that skips a test more than the first.
var recorded = map[string]struct{ fails, short, passes, skips string }{
	"go": {
		"=== RUN   TestTable\n=== RUN   TestTable/real\n    a_test.go:4: timed out after 2s\n    a_test.go:5: more\n--- FAIL: TestTable (0.00s)\n    --- FAIL: TestTable/real (0.00s)\n=== RUN   TestPanic\n--- FAIL: TestPanic (0.00s)\npanic: nil map [recovered]\n\nFAIL	x	0.154s\nFAIL",
		"TestTable/real: timed out after 2s, TestPanic: panic: nil map [recovered]",
		"--- PASS: TestTable (0.00s)\n    --- PASS: TestTable/real (0.00s)\n--- PASS: TestPanic (0.00s)\nPASS\nok  	x	0.1s",
		"--- PASS: TestTable (0.00s)\n    --- SKIP: TestTable/real (0.00s)\n--- PASS: TestPanic (0.00s)\nPASS",
	},
	"cargo": {
		"test t::ig ... ignored\ntest t::sp - should panic ... FAILED\ntest t::bad ... FAILED\n\nfailures:\n\n---- t::sp stdout ----\nnote: test did not panic as expected at src/lib.rs:1:215\n---- t::bad stdout ----\n\nthread 't::bad' (169020564) panicked at src/lib.rs:1:57:\nassertion `left == right` failed: sum\n  left: 1\n\ntest result: FAILED. 2 passed; 2 failed; 1 ignored",
		"t::bad: assertion `left == right` failed: sum",
		"test t::ig ... ignored\ntest t::sp - should panic ... ok\ntest t::bad ... ok\n\ntest result: ok. 4 passed; 0 failed; 1 ignored",
		"test t::ig ... ignored\ntest t::sp - should panic ... ok\ntest t::bad ... ignored, no db",
	},
	"pytest": {
		".FE [100%]\nFAILED test_a.py::test_p[c - d] - AssertionError: bad value\nERROR test_a.py::test_e - RuntimeError: no db\nFAILED test_a.py::test_q\n3 failed, 4 passed, 1 skipped, 2 errors in 0.01s",
		"test_a.py::test_p[c - d]: AssertionError: bad value, test_a.py::test_e: RuntimeError: no db",
		"PASSED test_a.py::test_p[c - d]\nPASSED test_a.py::test_e\nPASSED test_a.py::test_q\n8 passed, 1 skipped in 0.01s",
		"PASSED test_a.py::test_p[c - d]\nPASSED test_a.py::test_q\nSKIPPED [1] test_a.py:13: unconditional skip\n7 passed, 2 skipped in 0.01s",
	},
	"pytest -v": {
		"test_a.py::test_p[a b] PASSED                    [ 25%]\ntest_a.py::test_t PASSED [ 62%]\ntest_a.py::test_t ERROR [ 62%]\n=== short test summary info ===\nERROR test_a.py::test_t - RuntimeError: teardown\n==== 2 passed, 1 error in 0.01s ====",
		"test_a.py::test_t: RuntimeError: teardown",
		"test_a.py::test_p[a b] PASSED                    [ 25%]\ntest_a.py::test_t PASSED [ 62%]\n==== 2 passed in 0.01s ====",
		"test_a.py::test_p[a b] PASSED                    [ 25%]\ntest_a.py::test_t SKIPPED (no db)            [ 62%]\n==== 1 passed, 1 skipped in 0.01s ====",
	},
	"pytest -n": {
		"[gw0] [ 50%] PASSED test_a.py::test_ok \n[gw1] [100%] FAILED test_a.py::test_b \nFAILED test_a.py::test_b - late\n1 failed, 1 passed in 0.01s",
		"test_a.py::test_b: late",
		"[gw0] [ 50%] PASSED test_a.py::test_ok \n[gw1] [100%] PASSED test_a.py::test_b \n2 passed in 0.01s",
		"[gw0] [ 50%] PASSED test_a.py::test_ok \n[gw1] [100%] SKIPPED test_a.py::test_b \n1 passed, 1 skipped in 0.01s",
	},
	"unittest": {
		"test_doc (test_u.A.test_doc)\nA docstring line. ... FAIL\ntest_err (test_u.A.test_err) ... ERROR\ntest_ok (test_u.A.test_ok) ... ok\n\n======\nERROR: test_err (test_u.A.test_err)\n------\nTraceback (most recent call last):\n  File \"/x/test_u.py\", line 7, in test_err\n    raise ValueError(\"boom\")\n    ^^^^^\nValueError: boom\n\n======\nFAIL: test_doc (test_u.A.test_doc) (i=1)\nA docstring line.\n------\nTraceback (most recent call last):\n  File \"/x/test_u.py\", line 6, in test_doc\nAssertionError: 1 != 2\n\nRan 3 tests in 0.001s\n\nFAILED (failures=1, errors=1)",
		"test_err (test_u.A.test_err): ValueError: boom, test_doc (test_u.A.test_doc): AssertionError: 1 != 2",
		"test_doc (test_u.A.test_doc)\nA docstring line. ... ok\ntest_err (test_u.A.test_err) ... ok\ntest_ok (test_u.A.test_ok) ... ok\n\nRan 3 tests in 0.001s\n\nOK",
		"test_doc (test_u.A.test_doc)\nA docstring line. ... skipped 'no db'\ntest_err (test_u.A.test_err) ... ok\ntest_ok (test_u.A.test_ok) ... ok",
	},
	"unittest without -v": {
		"F\n======\nFAIL: test_a (m.T.test_a)\n------\nTraceback (most recent call last):\nAssertionError: late\n\nRan 1 test in 0.001s\n\nFAILED (failures=1)",
		"test_a (m.T.test_a): AssertionError: late",
		".\nRan 1 test in 0.001s\n\nOK",
		"s\nRan 1 test in 0.001s\n\nOK (skipped=1)",
	},
	"vitest": {
		" ✓ b.test.js (2 tests) 1ms\n ❯ a.test.js (3 tests | 1 failed) 6ms\n   ✓ ok one 1ms\n   × suite > bad > x 5ms\n     → sum\n FAIL  a.test.js > suite > bad > x\nAssertionError: sum: expected 1 to be 2 // Object.is equality\n Test Files  1 failed | 1 passed (2)\n      Tests  1 failed | 4 passed (5)",
		"a.test.js > suite > bad > x: AssertionError: sum: expected 1 to be 2 // Object.is equality",
		" ✓ b.test.js (2 tests) 1ms\n ✓ a.test.js (3 tests) 6ms\n      Tests  5 passed (5)",
		" ✓ b.test.js (2 tests) 1ms\n ✓ a.test.js (3 tests | 1 skipped) 6ms\n      Tests  4 passed | 1 skipped (5)",
	},
	"vitest verbose": {
		" ✓ b.test.js > b1 1ms\n × a.test.js > suite > bad > x 6ms\n   → sum\n FAIL  a.test.js > suite > bad > x\nError: Test timed out in 5000ms.\n      Tests  1 failed | 1 passed (2)",
		"a.test.js > suite > bad > x: Error: Test timed out in 5000ms.",
		" ✓ b.test.js > b1 1ms\n ✓ a.test.js > suite > bad > x (retry x1) 6ms\n      Tests  2 passed (2)",
		" ✓ b.test.js > b1 1ms\n ↓ a.test.js > suite > bad > x\n      Tests  1 passed | 1 skipped (2)",
	},
	"node": {
		"✔ ok one (0.355167ms)\n▶ suite\n  ✔ in ok (0.086458ms)\n  ✖ in bad (0.071709ms)\n✖ suite (0.822541ms)\nℹ tests 3\nℹ fail 1\n\n✖ failing tests:\n\ntest at a.test.js:4:42\n✖ in bad (0.071709ms)\n  Error: boom\n      at TestContext.<anonymous> (/x/a.test.js:4:65)",
		"in bad: Error: boom",
		"✔ ok one (0.355167ms)\n▶ suite\n  ✔ in ok (0.086458ms)\n  ✔ in bad (0.071709ms)\n✔ suite (0.822541ms)\nℹ tests 3\nℹ fail 0\nℹ cancelled 0",
		"✔ ok one (0.355167ms)\n▶ suite\n  ✔ in ok (0.086458ms)\n  ✔ in bad (0.071709ms) # TODO\n✔ suite (0.822541ms)",
	},
	"node tap": {
		"# Subtest: suite\n    # Subtest: in bad\n    not ok 1 - in bad\n      ---\n      duration_ms: 0.03\n      error: 'boom'\n      ...\n    1..1\nnot ok 1 - suite\n  ---\n  error: '1 subtest failed'\n  ...\n1..1\n# fail 1",
		"in bad: boom",
		"    ok 1 - in bad\n      ---\n      ...\n    1..1\nok 1 - suite\n1..1\n# fail 0",
		"    ok 1 - in bad # SKIP\n    1..1\nok 1 - suite\n1..1\n# fail 0",
	},
	"xcodebuild": {
		"Test Case '-[X.OldT testA]' passed (0.001 seconds).\n/x/a.swift:3: error: -[X.OldT testB] : XCTAssertEqual failed: (\"1\") is not equal to (\"2\") - sum\nTest Case '-[X.OldT testB]' failed (0.282 seconds).\nTest Suite 'OldT' failed at 2026-12-31 03:11:18.736.",
		"-[X.OldT testB]: XCTAssertEqual failed: (\"1\") is not equal to (\"2\") - sum",
		"Test Case '-[X.OldT testA]' passed (0.001 seconds).\nTest Case '-[X.OldT testB]' passed (0.282 seconds).\nTest Suite 'OldT' passed at 2026-12-31 03:11:18.736.",
		"Test Case '-[X.OldT testA]' passed (0.001 seconds).\nTest Case '-[X.OldT testB]' skipped (0.000 seconds).",
	},
	"swift testing": {
		"✔ Test good() passed after 0.001 seconds.\n✘ Test \"Named one\" recorded an issue at a.swift:5:32: Expectation failed: 1 == 2\n↳ 1 == 2 → false\n✘ Test p(i:) recorded an issue with 1 argument i → 2 at a.swift:6:93: Expectation failed: i == 1\n✘ Test \"Named one\" failed after 0.001 seconds with 1 issue.\n✘ Test p(i:) with 2 test cases failed after 0.001 seconds with 1 issue.\n✘ Suite S failed after 0.001 seconds with 1 issue.\n✘ Test run with 4 tests in 1 suite failed after 0.001 seconds with 2 issues.",
		"\"Named one\": Expectation failed: 1 == 2, p(i:): Expectation failed: i == 1",
		"✔ Test good() passed after 0.001 seconds.\n✔ Test \"Named one\" passed after 0.001 seconds.\n✔ Test p(i:) with 2 test cases passed after 0.001 seconds.\n✔ Test run with 4 tests in 1 suite passed after 0.001 seconds.",
		"➜ Test \"Named one\" skipped: \"x\"\n✔ Test p(i:) with 2 test cases passed after 0.001 seconds.",
	},
	"gradle": {
		"> Task :test FAILED\n\nFooTest > late() FAILED\n    org.opentest4j.AssertionFailedError at FooTest.kt:3\nFooTest > ok() PASSED\n\nBUILD FAILED in 2s",
		"FooTest > late()",
		"> Task :test\nFooTest > late() PASSED\nFooTest > ok() PASSED\n\nBUILD SUCCESSFUL in 2s",
		"FooTest > late() SKIPPED\nFooTest > ok() PASSED\n\nBUILD SUCCESSFUL in 2s",
	},
}

func TestWhatEveryRunnerNames(t *testing.T) {
	for name, row := range recorded {
		first, passes := printed(row.fails), printed(row.passes)
		if got := first.Names().Short(400); !first.Names().Failed() || got != row.short {
			t.Errorf("%s: %q", name, got)
		}
		if passes.Names().Failure() != "" || passes.Skips() != first.Skips() {
			t.Errorf("%s: a run that passes: %q, %d skipped", name, passes.Names().Failure(), passes.Skips())
		}
		if printed(row.skips).Skips() <= first.Skips() {
			t.Errorf("%s: the skip is not seen", name)
		}
	}
}

func TestAnOutputWithoutANamedFailure(t *testing.T) {
	for _, output := range []string{
		"", "a.go:3:1: undefined: x\nFAIL	x [build failed]\nFAIL", "--- PASS: TestA (0.00s)\npanic: test timed out after 1s",
		"3 passed, 1 error in 0.01s", "ERROR test_a.py - SyntaxError: x", " FAIL  a.test.js [ a.test.js ]\nError: x",
		"FAIL src/a.test.js\n  ● suite › bad", "✖ 2 problems (0 errors, 2 warnings)", "ERROR my_crate::db: connection lost", "error: test failed",
	} {
		if found := namesOf(output); found.Failed() {
			t.Errorf("%q names %v", output, found.failed)
		}
	}
}

func TestAFailureWithoutAName(t *testing.T) {
	for _, line := range []string{
		"FAIL	x	0.1s", "FAIL", "panic: late", "test result: FAILED. 1 passed", "FAILED (failures=1)", "1 passed, 1 error in 0.01s", "== 1 failed, 1 passed in 0.01s ==",
		"SUBFAILED[in] (i=1) test_a.py::test_sub - assert 0", "ERROR test_a.py", "      Tests  1 failed | 4 passed (5)", "Tests: 1 failed, 2 passed", "ℹ fail 1", "# cancelled 2",
		"✘ Test run with 4 tests failed after 1 seconds", "** TEST FAILED **", "BUILD FAILED in 1s", " FAIL  a.test.js [ a.test.js ]",
	} {
		if got := namesOf("--- PASS: TestA (0.00s)\n" + line); got.Failed() || got.Failure() != strings.TrimSpace(line) {
			t.Errorf("%q: %v", line, got)
		}
	}
	for _, line := range []string{"test result: ok. 2 passed; 0 failed", "4 passed in 0.01s", "ℹ fail 0", "Failed to connect once, again", "10 failed logins were read"} {
		if got := namesOf("--- PASS: TestA (0.00s)\n" + line).Failure(); got != "" {
			t.Errorf("%q: %v", line, got)
		}
	}
}

// TestTheMarkOfASwiftTestIsItsResult: its display name may hold the words of a result.
func TestTheMarkOfASwiftTestIsItsResult(t *testing.T) {
	if got := namesOf("✘ Test \"it passed after a retry\" failed after 0.1 seconds with 1 issue."); !got.Failed() {
		t.Error("a failed test counts as passed")
	}
	if got := namesOf("✔ Test \"it failed after a retry\" passed after 0.1 seconds."); got.Failure() != "" {
		t.Errorf("a passed test counts as failed: %q", got.Failure())
	}
}

func TestTheShortTextFits(t *testing.T) {
	first := namesOf(strings.Repeat("=== RUN   TestЖ\n    a_test.go:1: "+strings.Repeat("ж", 300)+"\n--- FAIL: TestЖ (0.00s)\n", 2) + "--- FAIL: " + strings.Repeat("B", 200) + "\n    a_test.go:1: late\n--- FAIL: C\n    a_test.go:1: x\n--- FAIL: D\n    a_test.go:1: x")
	if got := first.Short(100); len(got) > 100 || !strings.HasPrefix(got, "TestЖ: жж") || !strings.Contains(got, "…: late") || !strings.HasSuffix(got, ", +2 more") {
		t.Errorf("%d: %q", len(got), got)
	}
}
