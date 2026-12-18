"""Tests that a passing check tells passed tests from skipped ones, and says so when it could count none."""

import os
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace as Obj
from unittest import mock

from scripts import ci_scope_run as run
from scripts.step_tracking.ci_scope_activity import TestCounter
from scripts.step_tracking.ci_scope_results import COUNT_UNKNOWN, tests_passed


def counted(lines):
    counter = TestCounter()
    for line in lines:
        counter.feed(line)
    return counter.done, counter.skipped


def printing(*lines):
    """A command that prints `lines`, standing in for a test runner's output."""
    return [sys.executable, "-c", "\n".join(f"print({line!r})" for line in lines)]


class SkippedCountTests(unittest.TestCase):
    def test_a_test_that_did_not_run_is_counted_as_skipped_whatever_the_runner(self):
        lines = {
            "cargo": "test tests::slow ... ignored",
            "cargo with a reason": "test tests::slow ... ignored, needs the network",
            "go": "--- SKIP: TestX (0.00s)",
            "unittest": "test_only (test_demo.Case.test_only) ... skipped 'platform'",
            "node tap skip": "ok 2 - skipped one # SKIP",
            "node tap todo": "not ok 3 - todo one # TODO",
            "node spec skip": "﹣ skipped one (0.044833ms) # SKIP",
            "node spec todo": "⚠ todo one (0.060667ms) # TODO",
            "node spec skip with a reason": "﹣ skip reason (0.03ms) # needs the network",
            "node spec todo with a reason": "⚠ todo reason failing (0.07ms) # fix later",
            "node tap skip with a reason": "ok 4 - skip reason # SKIP needs the network",
            "unittest expected failure": "test_xf (test_m.T.test_xf) ... expected failure",
            "xcodebuild": "Test Case '-[ProbeTests.ProbeTests testSkipped]' skipped (0.000 seconds).",
            "swift testing": '➜ Test swiftDisabled() skipped: "not yet"',
            "swift testing known issue": "━ Test known() passed after 0.001 seconds with 1 known issue.",
            "node spec todo that passes": "✔ later (0.041542ms) # TODO",
            "node spec todo that passes, with a reason": "✔ runtime todo (0.050333ms) # later",
            "unittest skip whose reason has dots": "test_x (m.C) ... skipped 'waiting ... for the network'",
        }
        for name, line in lines.items():
            with self.subTest(name):
                self.assertEqual(counted([line]), (1, 1))

    def test_a_test_that_ran_is_not_skipped(self):
        lines = [
            "test a ... ok",
            "test b ... FAILED",
            "--- PASS: TestX (0.00s)",
            "test_x (m.C) ... ok",
            "ok 1 - foo",
            "not ok 2 - bar",
            "✔ b (0.1ms)",
        ]
        self.assertEqual(counted(lines), (7, 0))

    def test_a_test_that_ran_is_not_skipped_for_what_its_name_says(self):
        lines = [
            "✔ keeps # TODO markers (0.1ms)",
            "ok 3 - keeps \\# TODO markers",  # tap escapes a # in a name
            "test_us (test_m.T.test_us) ... unexpected success",
        ]
        self.assertEqual(counted(lines), (3, 0))

    def test_a_docstring_that_says_ignored_does_not_make_a_passed_test_skipped(self):
        lines = ["Blank lines are ... ignored by the parser ... ok", "Tabs are ... skipped too ... ok"]
        self.assertEqual(counted(lines), (2, 0))

    def test_a_node_suite_whose_own_tests_were_all_skipped_passed_nothing(self):
        spec = ["▶ parser", "  ﹣ a (0.442ms) # SKIP", "  ﹣ b (0.047083ms) # SKIP", "✔ parser (0.857ms)"]
        tap = ["# Subtest: parser", "    # Subtest: a", "    ok 1 - a # SKIP", "    ok 2 - b # SKIP", "ok 1 - parser"]
        self.assertEqual(counted(spec), (1, 1))
        self.assertEqual(counted(tap), (1, 1))
        self.assertEqual(counted([*spec, "✔ plain (0.1ms)"]), (2, 1))  # the next test is judged on its own

    def test_a_node_suite_whose_skipped_tests_sit_in_a_nested_suite_passed_nothing(self):
        spec = ["▶ outer", "  ▶ deep", "    ﹣ s3 (0.039959ms) # SKIP", "  ✔ deep (0.099625ms)", "✔ outer (0.17ms)"]
        tap = ["        ok 1 - s3 # SKIP", "    ok 1 - deep", "ok 3 - outer"]
        self.assertEqual(counted(spec), (1, 1))
        self.assertEqual(counted(tap), (1, 1))

    def test_a_node_suite_with_a_test_that_ran_in_a_nested_suite_is_a_passed_one(self):
        lines = [
            "▶ outer",
            "  ▶ deep",
            "    ✔ ran (0.1ms)",
            "  ✔ deep (0.2ms)",
            "  ﹣ s (0.1ms) # SKIP",
            "✔ outer (1ms)",
        ]
        self.assertEqual(counted(lines), (1, 0))

    def test_a_test_after_a_nested_suite_of_skipped_tests_is_judged_on_its_own(self):
        lines = [
            "▶ outer",
            "  ▶ deep",
            "    ﹣ s (0.1ms) # SKIP",
            "  ✔ deep (0.2ms)",
            "  ✔ ran (0.1ms)",
            "✔ outer (1ms)",
        ]
        self.assertEqual(counted(lines), (1, 0))

    def test_a_node_test_whose_subtests_were_all_skipped_reads_as_skipped_like_a_suite(self):
        # The spec reporter prints it exactly like a suite: fewer passed tests shown, never more.
        lines = ["▶ parent", "  ﹣ sub (0.043375ms) # SKIP", "✔ parent (0.164416ms)"]
        self.assertEqual(counted(lines), (1, 1))

    def test_what_is_kept_of_a_node_suite_never_decides_a_later_test(self):
        older_node = [
            "▶ parser",
            "  ﹣ a (0.2ms) # SKIP",
            "▶ parser (0.6ms)",
            "✔ plain (0.03ms)",
        ]  # suite close not counted
        self.assertEqual(counted(older_node), (1, 0))
        tap_failure_text = [
            "not ok 1 - flaky # TODO fix",
            "  error: |-",
            "      ﹣ fake (1ms) # SKIP",
            "# Subtest: real",
            "ok 2 - real",
        ]
        self.assertEqual(counted(tap_failure_text), (2, 1))
        recap_then_next_run = [
            "✖ failing tests:",
            "test at a.test.mjs:4:1",
            "✖ bad (0.3ms)",
            "      ﹣ fake (1ms) # SKIP",
            "✔ next run's test (0.1ms)",
        ]
        self.assertEqual(counted(recap_then_next_run), (1, 0))

    def test_nodes_closing_summary_ends_a_suite_left_open_so_a_later_run_is_not_judged_by_it(self):
        lines = [
            "▶ s",
            "  ✔ a (1ms)",
            "▶ s (2ms)",  # an older node closes a spec suite like this: it is not counted, the suite stays open
            "\u2139 tests 1",
            "\u2716 failing tests:",
            "test at a.test.mjs:1:1",
            "\u2716 bad (0.3ms)",
            "      \ufe63 fake (1ms) # SKIP",  # error text of the failure above
            "\u2714 next run's test (0.1ms)",
        ]
        self.assertEqual(counted(lines), (1, 0))

    def test_a_counted_node_line_ends_its_suite_so_later_indented_text_is_not_kept(self):
        lines = ["▶ s", "  ✔ in (1ms)", "✔ s (1ms)", "  ﹣ quoted (1ms) # SKIP", "✔ b (1ms)"]
        self.assertEqual(counted(lines), (2, 0))

    def test_a_nested_suite_closing_beside_a_skipped_test_folds_only_what_is_deeper(self):
        all_skipped = ["▶ A", "  ﹣ x (1ms) # SKIP", "  ▶ B", "    ﹣ s (1ms) # SKIP", "  ✔ B (1ms)", "✔ A (2ms)"]
        one_ran = ["▶ A", "  ✔ real (1ms)", "  ▶ B", "    ✔ r (1ms)", "  ﹣ B (1ms) # SKIP", "✔ A (2ms)"]
        self.assertEqual(counted(all_skipped), (1, 1))
        self.assertEqual(counted(one_ran), (1, 0))

    def test_a_large_node_suite_keeps_one_entry_per_depth_not_one_per_test(self):
        # One entry per result made every result scan them all: 100,000 results took over a minute.
        counter = TestCounter()
        lines = ["# Subtest: s", *(f"    ok {n} - x{n} # SKIP" for n in range(1, 5001)), "    ok 5001 - ran"]
        for line in lines:
            counter.feed(line)
        self.assertEqual(counter.suite, [(4, False)])
        counter.feed("ok 1 - s")
        self.assertEqual((counter.done, counter.skipped), (1, 0))

    def test_what_a_test_prints_at_column_0_inside_a_suite_does_not_end_it(self):
        spec = ["▶ after-log", "  ﹣ z (0.032ms) # SKIP", "teardown", "✔ after-log (150.478833ms)"]
        warning = [
            "▶ s",
            "  ﹣ z (0.03ms) # SKIP",
            "(node:123) Warning: something",
            "  ⚠ t (0.1ms) # TODO",
            "✔ s (1ms)",
        ]
        tap = [
            "# Subtest: tap-wrong-skip",
            "    # Subtest: p",
            "    ok 1 - p",
            "# todo2 log",
            "    # Subtest: t2",
            "    ok 2 - t2 # TODO",
            "ok 2 - tap-wrong-skip",
        ]
        self.assertEqual(counted(spec), (1, 1))
        self.assertEqual(counted(warning), (1, 1))
        self.assertEqual(counted(tap), (1, 0))

    def test_a_node_suite_with_a_test_that_ran_is_a_passed_one(self):
        lines = ["▶ parser", "  ✔ a (0.442ms)", "  ﹣ b (0.047083ms) # SKIP", "✔ parser (0.857ms)"]
        self.assertEqual(counted(lines), (1, 0))

    def test_lines_of_other_tools_are_no_tests(self):
        lines = [
            "✖ 2 problems (0 errors, 2 warnings)",  # eslint
            "➜ Explicit dependency on target 'Probe' in project 'Probe'",  # swift build
            "⚠ deprecated option (use --new)",
        ]
        self.assertEqual(counted(lines), (0, 0))

    def test_the_count_helper_imported_here_is_not_collected_by_pytest_as_a_test(self):
        self.assertIs(tests_passed.__test__, False)

    def test_vitest_summary_tells_passed_from_skipped_and_todo(self):
        cases = {
            "      Tests  9 passed (9)": (9, 0),
            "      Tests  1 passed | 2 skipped (3)": (3, 2),
            "      Tests  1 failed | 2 passed | 1 skipped | 1 todo (5)": (5, 2),
            "      Tests  3 skipped (3)": (3, 3),
            "\x1b[2m      Tests \x1b[22m \x1b[32m1 passed\x1b[39m\x1b[2m | \x1b[22m\x1b[33m2 skipped\x1b[39m (3)": (
                3,
                2,
            ),
        }
        for line, expected in cases.items():
            with self.subTest(line):
                self.assertEqual(counted([line]), expected)

    def test_the_live_count_and_its_total_still_include_skipped_tests(self):
        counter = TestCounter(2)  # cargo's listing counts ignored tests too
        got = [counter.feed(line) for line in ("test a ... ok", "test b ... ignored")]
        self.assertEqual(got[-1], {"step": "cargo test", "current": 2, "total": 2})

    def test_the_detail_shows_passed_and_skipped_apart(self):
        self.assertEqual(tests_passed(4, 4), "4 tests passed")
        self.assertEqual(tests_passed(4, 4, 1), "3 tests passed, 1 skipped")
        self.assertEqual(tests_passed(1, 1, 1), "0 tests passed, 1 skipped")
        self.assertEqual(tests_passed(7, 9, 1), "6 of 9 tests passed, 1 skipped: 2 fewer than expected")
        self.assertEqual(tests_passed(0, 0), "")


class CheckDetailTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        cache = mock.patch.dict(os.environ, {"XDG_CACHE_HOME": folder.name})
        cache.start()
        self.addCleanup(cache.stop)
        current = mock.patch.dict(run.CURRENT, {"check": "", "command": ""})  # a run sets the command label globally
        current.start()
        self.addCleanup(current.stop)

    def check(self, kind, command):
        return run._run_spec(Obj(id="tests", type=kind), [command], self.root, run.run_command)

    def test_a_passing_run_with_a_skipped_test_reports_both(self):
        command = printing("test_a (m.T) ... ok", "test_b (m.T) ... skipped 'why'")
        result = self.check("project-tests", command)
        self.assertEqual((result["status"], result["detail"]), ("passed", "1 tests passed, 1 skipped"))
        self.assertEqual(run.TESTS_RUN, {"done": 2, "total": 0, "skipped": 1})

    def test_the_skipped_tests_of_every_command_of_a_check_are_added_up(self):
        commands = [
            printing("test a ... ok", "test b ... ignored", "test c ... ignored"),
            printing("test d ... ok"),
            printing("test e ... ignored"),
        ]
        result = run._run_spec(Obj(id="tests", type="rust-quality"), commands, self.root, run.run_command)
        self.assertEqual((result["status"], result["detail"]), ("passed", "2 tests passed, 3 skipped"))

    def test_a_run_of_skipped_tests_only_does_not_say_a_test_passed(self):
        result = self.check("project-tests", printing("test tests::only ... ignored"))
        self.assertEqual((result["status"], result["detail"]), ("passed", "0 tests passed, 1 skipped"))

    def test_the_remembered_total_includes_skipped_tests_so_the_next_run_is_not_short(self):
        command = printing("test_a (m.T) ... ok", "test_b (m.T) ... skipped 'why'")
        self.check("project-tests", command)
        self.assertEqual(self.check("project-tests", command)["detail"], "1 tests passed, 1 skipped")
        self.assertEqual(run.TESTS_RUN["total"], 2)

    def test_a_test_check_whose_output_shows_no_test_says_the_count_is_unknown(self):
        for kind in ("project-tests", "python-pytest", "web-test"):
            with self.subTest(kind):
                result = self.check(kind, printing("..  [100%]"))  # what `pytest -qq` prints: no summary
                self.assertEqual((result["status"], result["detail"]), ("passed", COUNT_UNKNOWN))

    def test_a_check_that_runs_no_tests_keeps_an_empty_detail(self):
        self.assertEqual(self.check("rust-quality", printing("all good"))["detail"], "")
        self.assertEqual(self.check("python-quality", printing("all good"))["detail"], "")
        self.assertEqual(self.check("code-linter", printing("all good"))["detail"], "")

    def test_a_failed_test_check_keeps_its_failure_and_not_the_unknown_count(self):
        result = self.check("project-tests", [sys.executable, "-c", "import sys; print('boom'); sys.exit(1)"])
        self.assertEqual(result["status"], "failed")
        self.assertIn("boom", result["detail"])


if __name__ == "__main__":
    unittest.main()
