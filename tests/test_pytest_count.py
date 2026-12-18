"""Tests that a pytest run is counted from the summary pytest prints, with or without the live progress plugin."""

import contextlib
import io
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace as Obj
from unittest import mock

from scripts.step_tracking import ci_scope_activity as activity
from scripts import ci_scope_run as run
from scripts.step_tracking.ci_scope_activity import TestCounter

MARKER = '::ci-scope-progress:: {{"step":"pytest","current":{},"total":2,"detail":"tests/test_demo.py","version":1}}'


def counted(line):
    counter = TestCounter()
    counter.feed(line)
    return counter.done, counter.skipped


def printing(*lines):
    return [sys.executable, "-c", "\n".join(f"print({line!r})" for line in lines)]


class PytestSummaryTests(unittest.TestCase):
    def test_pytest_is_counted_from_the_summary_that_closes_its_run(self):
        cases = {
            "2 passed in 0.01s": (2, 0),
            "============================== 2 passed in 0.01s ===============================": (2, 0),
            "1 passed, 1 skipped, 1 xfailed, 1 xpassed in 0.01s": (4, 2),
            "======== 1 failed, 2 passed, 3 warnings in 61.02s (0:01:01) ========": (3, 0),
            "5 passed, 2 deselected, 1 rerun in 0.50s": (5, 0),
            "1 passed, 3 subtests passed in 0.02s": (1, 0),
            "\x1b[32m======== \x1b[32m\x1b[1m2 passed\x1b[0m\x1b[32m in 0.01s\x1b[0m\x1b[32m ========\x1b[0m": (2, 0),
        }
        for line, expected in cases.items():
            with self.subTest(line):
                self.assertEqual(counted(line), expected)

    def test_lines_that_are_no_pytest_summary_count_nothing(self):
        lines = (
            "no tests ran in 0.00s",
            "Ran 5 tests in 0.001s",
            "..  [100%]",
            "2 passed",
            "test result: ok. 2 passed; 0 failed; 0 ignored; finished in 0.00s",
            "ok  \tprobe\t0.428s",
        )
        for line in lines:
            with self.subTest(line):
                self.assertEqual(counted(line), (0, 0))

    def test_a_line_too_long_to_be_a_summary_is_not_parsed(self):
        # The summary patterns backtrack; a huge line must not reach them (it would hold up the gate's stop).
        warnings = ", 1 warning" * 100
        self.assertEqual(counted(f"1 passed{warnings} in 0.01s"), (0, 0))
        self.assertEqual(counted(f"      Tests  1 passed{' | 1 skipped' * 100} (101)"), (0, 0))
        self.assertEqual(counted("1 passed, 1 warning in 0.01s"), (1, 0))

    def test_a_summary_padded_to_a_wide_terminal_is_still_read(self):
        bar = "=" * 240  # pytest without -q pads to COLUMNS
        self.assertEqual(counted(f"{bar} 2 passed, 1 skipped in 0.01s {bar}"), (3, 1))

    def test_another_runners_line_in_a_pytest_run_brings_no_second_total(self):
        # The remembered total (9) counts pytest's tests; beside pytest's own total (2) it would change the bar.
        with (
            tempfile.TemporaryFile() as sink,
            mock.patch.dict(activity.CURRENT, {"check": "", "command": ""}),
            mock.patch.object(activity, "emit") as emit,
        ):
            tail = activity.MarkerTail(sink.fileno(), 9)
            for line in (MARKER.format(1), "test_helper (m.C) ... ok", MARKER.format(2)):
                sink.write(f"{line}\n".encode())
                sink.flush()
                tail._read()
        events = [call.args[0] for call in emit.call_args_list]
        self.assertEqual(
            [(event["step"], event.get("total")) for event in events],
            [("pytest", 2), ("unittest", None), ("pytest", 2)],
        )

    def test_the_summary_adds_no_live_event_of_its_own(self):
        counter = TestCounter(9)  # the plugin already reports live; a remembered total here would change the bar
        self.assertIsNone(counter.feed("2 passed in 0.01s"))
        self.assertEqual(counter.done, 2)


class PytestRunTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.spec = Obj(id="python-pytest", type="python-pytest")
        current = mock.patch.dict(run.CURRENT, {"check": "", "command": ""})  # a run sets the command label globally
        current.start()
        self.addCleanup(current.stop)

    def run_check(self, command, **env):
        err = io.StringIO()
        with (
            mock.patch.dict(os.environ, {"XDG_CACHE_HOME": str(self.root), "CI_SCOPE_ACTIVITY": "0", **env}),
            contextlib.redirect_stderr(err),
        ):
            result = run._run_spec(self.spec, [command], self.root, run.run_command)
            saved = run.remembered_total(command, self.root)
        lines = [line for line in err.getvalue().splitlines() if line.startswith("@@activity ")]
        return result, saved, [json.loads(line.removeprefix("@@activity ")) for line in lines]

    def test_a_passing_pytest_run_reports_its_count_and_saves_the_total(self):
        result, saved, _ = self.run_check(printing("..s  [100%]", "2 passed, 1 skipped in 0.01s"))
        self.assertEqual((result["status"], result["detail"]), ("passed", "2 tests passed, 1 skipped"))
        self.assertEqual(run.TESTS_RUN, {"done": 3, "total": 0, "skipped": 1})
        self.assertEqual(saved, 3)

    def test_with_the_live_plugin_the_tests_are_counted_once_and_the_total_stays_pytests_own(self):
        command = printing(MARKER.format(0), MARKER.format(2), "2 passed in 0.01s")
        with mock.patch.dict(os.environ, {"XDG_CACHE_HOME": str(self.root)}):
            run.remember_total(command, self.root, 9)  # an older, longer run
        result, saved, events = self.run_check(command, CI_SCOPE_ACTIVITY="1")
        self.assertEqual(run.TESTS_RUN, {"done": 2, "total": 9})
        self.assertEqual(result["detail"], "2 of 9 tests passed: 7 fewer than expected")
        self.assertEqual(saved, 2)
        self.assertEqual({event["total"] for event in events if "total" in event}, {2})


if __name__ == "__main__":
    unittest.main()
