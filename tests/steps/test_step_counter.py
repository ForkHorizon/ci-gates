"""Tests for counting one step of a check towards the whole check's total, worded as tests or as a build."""

import os
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

from scripts.step_tracking import step_counter
from scripts.step_tracking.step_plan import StepPlan


def plan(runner="cargo", totals=(100, 20), listed=(True, True), done=0, name="core"):
    steps = [{"name": name, "runner": runner}, {"name": "web", "runner": "vitest"}]
    return StepPlan("o/r", "tests", steps, list(totals), list(listed), done=done)


def feed(counter, lines):
    return [event for event in (counter.feed(line) for line in lines) if event]


class StepCounterTests(unittest.TestCase):
    def setUp(self):
        current = mock.patch.dict(step_counter.CURRENT, {"check": "project-tests", "command": ""})
        current.start()
        self.addCleanup(current.stop)

    def test_tests_count_on_top_of_earlier_steps_against_the_whole_total(self):
        counter = step_counter.StepCounter(plan(done=10), Path())
        got = feed(counter, ["     Running unittests src/lib.rs (target/debug/deps/core-1)", "test a ... ok"])
        self.assertEqual(
            got,
            [
                {
                    "check": "project-tests",
                    "state": "running",
                    "step": "tests",
                    "current": 11,
                    "total": 120,
                    "detail": "core · cargo · lib.rs",
                }
            ],
        )

    def test_a_remembered_part_makes_the_total_approximate_and_a_count_past_it_drops_it(self):
        approximate = plan(totals=(1, 20), listed=(True, False))
        got = feed(step_counter.StepCounter(approximate, Path()), ["test a ... ok"])
        self.assertEqual((got[0]["total"], got[0]["approx"]), (21, True))
        listed = plan(totals=(1, 0), listed=(True, False))  # a remembered 0 is no doubt
        got = feed(step_counter.StepCounter(listed, Path()), ["test a ... ok", "test b ... ok"])
        self.assertEqual((got[0]["total"], "approx" in got[0]), (1, False))
        self.assertNotIn("total", got[1], "a total below the count would be a lie")
        unknown = plan(totals=(5, None))
        self.assertNotIn("total", feed(step_counter.StepCounter(unknown, Path()), ["test a ... ok"])[0])

    def test_the_compile_bar_is_a_build_never_a_test_count(self):
        got = feed(step_counter.StepCounter(plan(), Path()), ["    Building [=====>   ] 220/222: serde, tokio"])
        self.assertEqual(
            got[0],
            {
                "check": "project-tests",
                "state": "running",
                "step": "build",
                "current": 220,
                "total": 222,
                "detail": "core · serde, tokio",
            },
        )

    def test_pytest_plugin_markers_count_towards_the_check(self):
        pytest_step = plan(runner="pytest", done=4)
        pytest_step.commands = [["/bin/sh", "-c", "python3 -m pytest -q"], ["/bin/sh", "-c", "npx vitest run"]]
        counter = step_counter.StepCounter(pytest_step, Path())
        event = counter.event(counter.marker({"step": "pytest", "current": 3, "total": 7}))
        self.assertEqual((event["step"], event["current"], event["total"]), ("tests", 7, 27))  # pytest's 7, not 100
        gate = counter.event(counter.marker({"step": "lint", "current": 1, "total": 2}))
        self.assertEqual(gate["step"], "lint")

    def test_vitest_counts_per_file_and_its_summary_replaces_the_files(self):
        counter = step_counter.StepCounter(plan(runner="vitest"), Path())
        lines = [
            " \u2713 a.test.js (3 tests | 1 skipped) 1ms",
            " \u276f b.test.js (1 test | 1 failed) 2ms",
            "      Tests  1 failed | 2 passed | 1 skipped (4)",
        ]
        got = feed(counter, lines)
        self.assertEqual([event["current"] for event in got], [2, 3, 3])  # the listed total leaves skips out
        self.assertEqual((counter.done, counter.skipped), (4, 1))

    def test_vitest_file_lines_count_only_in_a_vitest_step(self):
        counter = step_counter.StepCounter(plan(runner="other"), Path())
        self.assertEqual(feed(counter, [" \u2713 a.test.js (3 tests) 1ms"]), [])

    def test_unittest_without_verbose_output_is_counted_from_its_closing_line_once(self):
        quiet = step_counter.StepCounter(plan(runner="unittest"), Path())
        got = feed(quiet, ["......", "Ran 6 tests in 0.1s", "", "OK (skipped=2)"])
        self.assertEqual((got[-1]["current"], quiet.done, quiet.skipped), (6, 6, 2))
        verbose = step_counter.StepCounter(plan(runner="unittest"), Path())
        feed(verbose, ["test_a (m.T) ... ok", "test_b (m.T) ... ok", "Ran 2 tests in 0.1s", "OK"])
        self.assertEqual(verbose.done, 2)

    def test_gradle_counts_its_test_lines(self):
        counter = step_counter.StepCounter(plan(runner="gradle"), Path())
        got = feed(counter, ["> Task :app:test FAILED", "a.FooTest > bar() PASSED", "a.FooTest > baz() SKIPPED"])
        self.assertEqual([event["current"] for event in got], [1, 2])
        self.assertEqual(counter.skipped, 1)

    def test_gradle_counts_the_reports_it_writes_while_it_runs(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            counter = step_counter.StepCounter(plan(runner="gradle"), root)
            reports = root / "app/build/test-results/testDebugUnitTest"
            reports.mkdir(parents=True)
            (reports / "TEST-a.FooTest.xml").write_text('<?xml?>\n<testsuite name="a" tests="3" skipped="1" f="0">')
            (reports / "TEST-b.BarTest.xml").write_text('<testsuite name="b" tests="2" skipped="0">')
            old = reports / "TEST-c.OldTest.xml"
            old.write_text('<testsuite name="c" tests="9">')
            os.utime(old, (time.time() - 3600, time.time() - 3600))  # from an earlier run
            (reports / "TEST-d.Link.xml").symlink_to(reports / "TEST-b.BarTest.xml")
            event = counter.tick(True)
            self.assertEqual((event["current"], counter.done, counter.skipped), (5, 5, 1))
            (reports / "TEST-e.NewTest.xml").write_text('<testsuite name="e" tests="4">')
            self.assertIsNone(counter.tick(), "looked again too soon")
            self.assertEqual(counter.tick(True)["current"], 9, "the end of the step always looks")


if __name__ == "__main__":
    unittest.main()
