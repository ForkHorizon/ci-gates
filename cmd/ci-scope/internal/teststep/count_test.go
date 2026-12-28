// Tests which lines count as tests and which of those as skipped (ported from Python).
package teststep

import (
	"strings"
	"testing"
)

func counted(lines ...string) tally {
	var counter Counter
	for _, line := range lines {
		counter.Line(line)
	}
	return counter.tally
}

var bar = strings.Repeat("=", 240) // pytest without -q pads to COLUMNS

var oneLine = map[string]tally{
	"test tests::slow ... ignored":                                           {1, 1},
	"test tests::slow ... ignored, needs the network":                        {1, 1},
	"--- SKIP: TestX (0.00s)":                                                {1, 1},
	"test_only (test_demo.Case.test_only) ... skipped 'platform'":            {1, 1},
	"ok 2 - skipped one # SKIP":                                              {1, 1},
	"not ok 3 - todo one # TODO":                                             {1, 1},
	"﹣ skipped one (0.044833ms) # SKIP":                                      {1, 1},
	"⚠ todo one (0.060667ms) # TODO":                                         {1, 1},
	"﹣ skip reason (0.03ms) # needs the network":                             {1, 1},
	"⚠ todo reason failing (0.07ms) # fix later":                             {1, 1},
	"ok 4 - skip reason # SKIP needs the network":                            {1, 1},
	"test_xf (test_m.T.test_xf) ... expected failure":                        {1, 1},
	"Test Case '-[ProbeTests.ProbeTests testSkipped]' skipped (0.000 secs).": {1, 1},
	`➜ Test swiftDisabled() skipped: "not yet"`:                              {1, 1},
	"━ Test known() passed after 0.001 seconds with 1 known issue.":          {1, 1},
	"✔ later (0.041542ms) # TODO":                                            {1, 1},
	"✔ runtime todo (0.050333ms) # later":                                    {1, 1},
	"test_x (m.C) ... skipped 'waiting ... for the network'":                 {1, 1},

	"test a ... ok":             {1, 0},
	"test b ... FAILED":         {1, 0},
	"--- PASS: TestX (0.00s)":   {1, 0},
	"test_x (m.C) ... ok":       {1, 0},
	"ok 1 - foo":                {1, 0},
	"not ok 2 - bar":            {1, 0},
	"✔ b (0.1ms)":               {1, 0},
	"Test Case '-[A b]' passed": {1, 0},
	// What its name or its docstring says makes no test skipped.
	"✔ keeps # TODO markers (0.1ms)":                      {1, 0},
	`ok 3 - keeps \# TODO markers`:                        {1, 0},
	"test_us (test_m.T.test_us) ... unexpected success":   {1, 0},
	"Blank lines are ... ignored by the parser ... ok":    {1, 0},
	"Tabs are ... skipped too ... ok":                     {1, 0},
	"Tabs are ... skipped too ... ERROR":                  {1, 0},
	"Tabs are ... skipped too ... ok ... skipped 'later'": {1, 1},

	"✖ 2 problems (0 errors, 2 warnings)":                         {}, // eslint
	"➜ Explicit dependency on target 'Probe' in project 'Probe'":  {}, // swift build
	"⚠ deprecated option (use --new)":                             {},
	"✔ Test run with 3 tests in 1 suite passed after 0.1 seconds": {},
	"    --- PASS: TestX/sub (0.00s)":                             {},
	"    ok 1 - nested":                                           {},
	"....  [ 10%]":                                                {},
	"Compiling foo":                                               {},
	"":                                                            {},

	"      Tests  9 passed (9)":                                                           {9, 0},
	"      Tests  1 passed | 2 skipped (3)":                                               {3, 2},
	"      Tests  1 failed | 2 passed | 1 skipped | 1 todo (5)":                           {5, 2},
	"      Tests  3 skipped (3)":                                                          {3, 3},
	"\x1b[2m      Tests \x1b[22m \x1b[32m1 passed\x1b[39m\x1b[2m | \x1b[33m2 skipped (3)": {3, 2},

	"2 passed in 0.01s": {2, 0},
	"============================== 2 passed in 0.01s ===============================":                {2, 0},
	"1 passed, 1 skipped, 1 xfailed, 1 xpassed in 0.01s":                                              {4, 2},
	"======== 1 failed, 2 passed, 3 warnings in 61.02s (0:01:01) ========":                            {3, 0},
	"5 passed, 2 deselected, 1 rerun in 0.50s":                                                        {5, 0},
	"1 passed, 3 subtests passed in 0.02s":                                                            {1, 0},
	"\x1b[32m======== \x1b[32m\x1b[1m2 passed\x1b[0m\x1b[32m in 0.01s\x1b[0m\x1b[32m ========\x1b[0m": {2, 0},
	bar + " 2 passed, 1 skipped in 0.01s " + bar:                                                      {3, 1},
	"no tests ran in 0.00s":                                                                           {},
	"Ran 5 tests in 0.001s":                                                                           {},
	"2 passed":                                                                                        {},
	"test result: ok. 2 passed; 0 failed; 0 ignored; finished in 0.00s":                               {},
	"ok  \tprobe\t0.428s":                                                                             {},
	"1 passed" + strings.Repeat(", 1 warning", 100) + " in 0.01s":                                     {},
	"      Tests  1 passed" + strings.Repeat(" | 1 skipped", 100):                                     {},
	"999999999999999999999999 passed, 1 skipped in 0.01s":                                             {maxCount + 1, 1},
	"5000000000 passed in 0.01s":                                                                      {maxCount, 0},
	"      Tests  1 passed (99999999999999999999999999)":                                              {maxCount, maxCount - 1},
}

func TestOneLine(t *testing.T) {
	t.Parallel()
	for line, want := range oneLine {
		t.Run(line[:min(len(line), 60)], func(t *testing.T) {
			if got := counted(line); got != want {
				t.Errorf("%q: %v, want %v", line, got, want)
			}
		})
	}
}

func TestTheLongestSummary(t *testing.T) {
	t.Parallel()
	sized := func(size int) string {
		const start, end = "1 passed, 1 ", " in 0.01s"
		return "\x1b[32m== " + start + strings.Repeat("w", size-len(start)-len(end)) + end + " ==\x1b[0m" // neither color nor padding counts
	}
	if at, over := counted(sized(400)), counted(sized(401)); at != (tally{1, 0}) || over != (tally{}) {
		t.Errorf("400 characters: %v, 401: %v", at, over)
	}
}

func TestNodeSuites(t *testing.T) {
	t.Parallel()
	for name, row := range map[string]struct {
		text string
		want tally
	}{
		"all skipped":                 {"▶ parser|  ﹣ a (0.442ms) # SKIP|  ﹣ b (0.047083ms) # SKIP|✔ parser (0.857ms)", tally{1, 1}},
		"the next is judged alone":    {"▶ parser|  ﹣ a (0.442ms) # SKIP|✔ parser (0.857ms)|✔ plain (0.1ms)", tally{2, 1}},
		"tap, all skipped":            {"# Subtest: parser|    # Subtest: a|    ok 1 - a # SKIP|    ok 2 - b # SKIP|ok 1 - parser", tally{1, 1}},
		"one ran":                     {"▶ parser|  ✔ a (0.442ms)|  ﹣ b (0.047083ms) # SKIP|✔ parser (0.857ms)", tally{1, 0}},
		"nested, all skipped":         {"▶ outer|  ▶ deep|    ﹣ s3 (0.03ms) # SKIP|  ✔ deep (0.09ms)|✔ outer (0.17ms)", tally{1, 1}},
		"tap, nested, all skipped":    {"        ok 1 - s3 # SKIP|    ok 1 - deep|ok 3 - outer", tally{1, 1}},
		"nested, one ran":             {"▶ outer|  ▶ deep|    ✔ ran (0.1ms)|  ✔ deep (0.2ms)|  ﹣ s (0.1ms) # SKIP|✔ outer (1ms)", tally{1, 0}},
		"one ran after a nested one":  {"▶ outer|  ▶ deep|    ﹣ s (0.1ms) # SKIP|  ✔ deep (0.2ms)|  ✔ ran (0.1ms)|✔ outer (1ms)", tally{1, 0}},
		"a test with subtests":        {"▶ parent|  ﹣ sub (0.043375ms) # SKIP|✔ parent (0.164416ms)", tally{1, 1}},
		"older node closes otherwise": {"▶ parser|  ﹣ a (0.2ms) # SKIP|▶ parser (0.6ms)|✔ plain (0.03ms)", tally{1, 0}},
		"text of a tap failure":       {"not ok 1 - flaky # TODO fix|  error: \\|-|      ﹣ fake (1ms) # SKIP|# Subtest: real|ok 2 - real", tally{2, 1}},
		"a run after the failures":    {"✖ failing tests:|test at a.test.mjs:4:1|✖ bad (0.3ms)|      ﹣ fake (1ms) # SKIP|✔ next (0.1ms)", tally{1, 0}},
		"a suite left open":           {"▶ s|  ✔ a (1ms)|▶ s (2ms)|ℹ tests 1|✖ failing tests:|test at a.test.mjs:1:1|✖ bad (0.3ms)|      ﹣ fake (1ms) # SKIP|✔ next (0.1ms)", tally{1, 0}},
		"indented text after it":      {"▶ s|  ✔ in (1ms)|✔ s (1ms)|  ﹣ quoted (1ms) # SKIP|✔ b (1ms)", tally{2, 0}},
		"folds only what is deeper":   {"▶ A|  ﹣ x (1ms) # SKIP|  ▶ B|    ﹣ s (1ms) # SKIP|  ✔ B (1ms)|✔ A (2ms)", tally{1, 1}},
		"and keeps what ran":          {"▶ A|  ✔ real (1ms)|  ▶ B|    ✔ r (1ms)|  ﹣ B (1ms) # SKIP|✔ A (2ms)", tally{1, 0}},
		"a log line at column 0":      {"▶ after-log|  ﹣ z (0.032ms) # SKIP|teardown|✔ after-log (150.478833ms)", tally{1, 1}},
		"a warning at column 0":       {"▶ s|  ﹣ z (0.03ms) # SKIP|(node:123) Warning: something|  ⚠ t (0.1ms) # TODO|✔ s (1ms)", tally{1, 1}},
		"tap, a log line":             {"# Subtest: w|    # Subtest: p|    ok 1 - p|# todo2 log|    # Subtest: t2|    ok 2 - t2 # TODO|ok 2 - w", tally{1, 0}},
		"failures listed again":       {"✖ a (0.2ms)|✔ b (0.1ms)|ℹ tests 2|✖ failing tests:||test at tests/a.test.ts:1:1|✖ a (0.2ms)|  Error: x", tally{2, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := counted(strings.Split(row.text, "|")...); got != row.want {
				t.Errorf("%v, want %v", got, row.want)
			}
		})
	}
}

func TestALargeNodeSuiteKeepsOneEntryPerDepth(t *testing.T) {
	t.Parallel()
	counter := Counter{}
	counter.Line("# Subtest: s")
	for range 5000 {
		counter.Line("    ok 1 - x # SKIP")
	}
	counter.Line("    ok 5001 - ran")
	if len(counter.suite) != 1 || counter.suite[0] != (depth{4, false}) {
		t.Errorf("%d entries", len(counter.suite))
	}
	if counter.Line("ok 1 - s"); counter.tally != (tally{1, 0}) {
		t.Errorf("%v", counter.tally)
	}
}

func TestThePlainEvents(t *testing.T) {
	t.Parallel()
	counter, got := Counter{total: 4}, []string{}
	for _, line := range []string{
		"     Running unittests src/main.rs (target/debug/deps/cp-7818)", "running 2 tests", "test a ... ok", "test b ... ignored",
		"     Running tests/it.rs (target/debug/deps/it-49bd)", "test c ... ok",
		"   Doc-tests cp", "test src/lib.rs - f (line 3) ... ok", "test one too many ... ok", "2 passed in 0.01s", "--- PASS: TestX (0.00s)",
	} {
		if event := counter.Line(line); event != nil {
			total := "none"
			if event.Total != nil {
				total = string(rune('0' + *event.Total))
			}
			got = append(got, strings.Join([]string{event.Step, string(rune('0' + *event.Current)), total, event.Detail}, "/"))
		}
	}
	want := "cargo test/1/4/main.rs cargo test/2/4/main.rs cargo test/3/4/it.rs cargo test/4/4/doc-tests cp cargo test/5/none/doc-tests cp go test/8/none/"
	if strings.Join(got, " ") != want {
		t.Errorf("%s\nwant %s", strings.Join(got, " "), want)
	}
}
