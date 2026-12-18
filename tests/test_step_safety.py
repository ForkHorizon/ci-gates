"""Tests for what a step may not do: list by running the tests, trust a marker from the output, lose a good count."""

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

from scripts import ci_scope_run as run
from scripts.step_tracking import remembered_total as remembered
from scripts.step_tracking import step_counter as counting

PLAN_MODULE = sys.modules[run.StepPlan.__module__]


def printing(*lines, code=0):
    body = "\n".join(f"print({line!r}, flush=True)" for line in lines)
    return [sys.executable, "-c", f"{body}\nimport sys; sys.exit({code})"]


class StepLane(unittest.TestCase):
    """A tests lane run through the check runner, the way the agent runs it."""

    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        for patch in (
            mock.patch.dict(os.environ, {"XDG_CACHE_HOME": folder.name, "CI_SCOPE_ACTIVITY": "1"}),
            mock.patch.dict(run.CURRENT, {"check": "project-tests", "command": ""}),
            mock.patch.dict(counting.CURRENT, {"check": "project-tests", "command": ""}),
        ):
            patch.start()
            self.addCleanup(patch.stop)

    def run_lane(self, named, commands, check="project-tests"):
        spec = Obj(id=check, type="project-tests", params={"steps": named})
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            result = run._run_spec(
                spec,
                commands,
                self.root,
                run.run_command,
                run.StepPlan("o/r", "tests", named),
            )
        return result, [json.loads(line.split(" ", 1)[1]) for line in err.getvalue().splitlines() if "@@" in line]


class StepSafetyTests(StepLane):
    def test_a_marker_printed_by_a_test_cannot_speak_for_another_check_or_reset_the_plan(
        self,
    ):
        forged = '::ci-scope-progress::{"step":"x","check":"protected-files","state":"passed","detail":"token=abc"}'
        planned = '::ci-scope-progress::{"step":"x","plan":["a"]}'
        _, events = self.run_lane(
            [{"name": "unit", "runner": "other"}],
            [printing(forged), printing(planned)][:1],
        )
        _, more = self.run_lane([{"name": "unit", "runner": "other"}], [printing(planned)])
        for event in events + more:
            self.assertNotIn("plan", event)
            if "check" in event and event.get("state") not in {"passed", "failed"}:
                self.assertEqual((event["check"], event["state"]), ("project-tests", "running"))
        self.assertNotIn({"protected-files"}, [{event.get("check")} for event in events])

    def test_pytests_own_total_counts_for_its_step(self):
        marker = '::ci-scope-progress::{"step":"pytest","current":1,"total":4}'
        fake = self.root / "bin" / "pytest"  # a stand-in on PATH, so the step is pytest alone
        fake.parent.mkdir()
        fake.write_text(f"#!/bin/sh\necho '{marker}'\n")
        fake.chmod(0o755)
        with mock.patch.dict(os.environ, {"PATH": f"{fake.parent}{os.pathsep}{os.environ['PATH']}"}):
            _, events = self.run_lane([{"name": "py", "runner": "other"}], [["/bin/sh", "-c", "pytest -q"]])
        tests = [event for event in events if event.get("step") == "tests"]
        self.assertEqual((tests[-1]["current"], tests[-1]["total"]), (1, 4))
        self.assertNotIn("approx", tests[-1])

    def remembered(self, name="unit"):
        return remembered.remembered_count(remembered.step_key("o/r", "tests", name))

    def test_a_red_run_never_lowers_the_count_and_a_green_one_does(self):
        named = [{"name": "unit", "runner": "node"}]
        self.run_lane(named, [printing("ok 1 - a", "ok 2 - b", "ok 3 - c")])
        self.run_lane(named, [printing("error: does not compile", code=101)])
        self.assertEqual(self.remembered(), 3)
        self.run_lane(named, [printing("ok 1 - a", code=1)])
        self.assertEqual(self.remembered(), 3, "a red run that stopped early is not the whole count")
        self.run_lane(named, [printing(*(f"ok {n} - t" for n in range(1, 6)), code=1)])
        self.assertEqual(self.remembered(), 5, "a red run that ran more raises it")
        self.run_lane(named, [printing("ok 1 - a", "ok 2 - b")])
        self.assertEqual(self.remembered(), 2, "a green run is the count")

    def test_a_red_run_of_nothing_is_not_remembered_as_zero(self):
        self.run_lane([{"name": "unit", "runner": "node"}], [printing("boom", code=1)])
        self.assertIsNone(self.remembered())

    def test_a_remembered_total_never_reports_fewer_than_expected(self):
        named = [{"name": "unit", "runner": "node"}]
        self.run_lane(named, [printing("ok 1 - a", "ok 2 - b", "ok 3 - c")])
        result, _ = self.run_lane(named, [printing("ok 1 - a", "ok 2 - b")])
        self.assertEqual(result["detail"], "2 tests passed")

    def test_a_failed_save_leaves_no_temporary_file(self):
        folder = remembered._totals_file().parent
        with (
            mock.patch.object(remembered.os, "replace", side_effect=OSError("full")),
            contextlib.redirect_stderr(io.StringIO()),
        ):
            remembered.remember_count("k", 1)
        self.assertEqual(list(folder.glob("*.tmp")), [])

    def test_each_step_is_listed_just_before_it_runs_so_an_earlier_step_can_install(
        self,
    ):
        marker = self.root / "installed"
        seen = []

        def listed(runner, command, cwd, env, counter=None):
            if runner == "vitest":
                seen.append(marker.exists())
            return 1

        named = [
            {"name": "install", "runner": "other"},
            {"name": "web", "runner": "vitest"},
        ]
        commands = [
            [sys.executable, "-c", f"open({str(marker)!r}, 'w')"],
            printing(" ✓ a.test.ts (1 test) 3ms"),
        ]
        with mock.patch.object(PLAN_MODULE, "listed_count", side_effect=listed):
            self.run_lane(named, commands)
        self.assertEqual(seen, [True])

    def test_a_later_step_that_has_counted_nothing_reports_no_count(self):
        named = [{"name": "a", "runner": "node"}, {"name": "b", "runner": "other"}]
        _, events = self.run_lane(named, [printing("ok 1 - a"), printing("quiet")])
        starts = [event for event in events if event.get("step") == "tests" and event.get("detail", "").startswith("b")]
        self.assertTrue(starts)
        self.assertNotIn("current", starts[0])
        self.assertNotIn("total", starts[0], "no [0/total]: the step change must not read as a reset")
        self.assertIn("1 so far", starts[0]["detail"])

    def test_an_old_config_with_cargo_test_still_gets_its_listed_total(self):
        named = [{"name": "tests", "runner": "other"}]
        with mock.patch.object(PLAN_MODULE, "listed_count", return_value=2):
            _, events = self.run_lane(named, [printing("test a ... ok", "test b ... ok")])
        tests = [event for event in events if event.get("step") == "tests"]
        self.assertEqual({event.get("total") for event in tests}, {2})
        self.assertNotIn("approx", tests[-1])

    def test_vitest_skips_do_not_push_the_count_past_its_listed_total(self):
        named = [
            {"name": "web", "runner": "vitest"},
            {"name": "after", "runner": "other"},
        ]
        lines = [" ✓ a.test.ts (3 tests | 1 skipped) 3ms", " ✓ b.test.ts (2 tests) 3ms"]
        with mock.patch.object(
            PLAN_MODULE, "listed_count", side_effect=lambda runner, *_: 4 if runner == "vitest" else None
        ):
            self.run_lane(named, [printing(*lines), printing("ok 1 - z")])  # the later step's count is remembered
            _, events = self.run_lane(named, [printing(*lines), printing("ok 1 - z")])
        tests = [event for event in events if event.get("step") == "tests"]
        web = [event for event in tests if event.get("detail", "").startswith("web")]
        self.assertEqual((web[-1]["current"], web[-1]["total"]), (4, 5))


if __name__ == "__main__":
    unittest.main()
