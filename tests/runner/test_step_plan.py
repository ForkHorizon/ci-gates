"""Tests for a check's steps: typed steps from the server, one total before they run, remembered counts."""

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

from scripts.ci_runner import ci_scope_adapters as adapters
from scripts import ci_scope_run as run
from scripts.ci_runner import server_config
from scripts.step_tracking import step_plan as steps


def printing(*lines, code=0):
    body = "\n".join(f"print({line!r}, flush=True)" for line in lines)
    return [sys.executable, "-c", f"{body}\nimport sys; sys.exit({code})"]


class LaneStepsTests(unittest.TestCase):
    def test_a_bare_command_is_one_other_step_named_tests(self):
        self.assertEqual(
            steps.lane_steps({"enabled": True, "command": "make test"}),
            [{"name": "tests", "runner": "other", "command": "make test"}],
        )

    def test_typed_steps_are_kept_and_an_unknown_runner_is_other(self):
        lane = {
            "enabled": True,
            "command": "(\ncargo test\n) && (\nnpx vitest run\n)",
            "steps": [
                {"name": "core", "runner": "cargo", "command": "cargo test"},
                {"name": "web", "runner": "jest", "command": "npx vitest run"},
            ],
        }
        self.assertEqual(
            [(step["name"], step["runner"], step["command"]) for step in steps.lane_steps(lane)],
            [("core", "cargo", "cargo test"), ("web", "other", "npx vitest run")],
        )

    def test_the_server_config_runs_each_step_as_its_own_command(self):
        config = {
            "schema": 1,
            "lanes": {
                "code-rules": {"enabled": False},
                "agent-guard": {"enabled": False},
                "language": {"enabled": False, "adapters": []},
                "tests": {
                    "enabled": True,
                    "command": "x",
                    "steps": [
                        {"name": "a", "runner": "cargo", "command": "cargo test"},
                        {"name": "b", "runner": "node", "command": "cd web && node --test"},
                    ],
                },
            },
        }
        with tempfile.TemporaryDirectory() as folder, mock.patch.dict(os.environ, {}):
            spec = server_config.build_check_specs(config, Path(folder))[0]
            commands = adapters.commands_for(spec, Path(folder), Path(folder), ("a" * 40, "b" * 40))
        self.assertEqual(commands, [["/bin/sh", "-c", "cargo test"], ["/bin/sh", "-c", "cd web && node --test"]])
        self.assertEqual(steps.check_steps(spec, commands)[0], "tests")

    def test_other_checks_are_steps_named_by_their_commands(self):
        spec = Obj(id="rust-quality", type="rust-quality", params={})
        lane, named = steps.check_steps(spec, [["cargo", "fmt"], ["cargo", "clippy"]])
        self.assertEqual(
            (lane, [step["name"] for step in named]), ("rust-quality", ["cargo fmt 1/2", "cargo clippy 2/2"])
        )


class StepRunTests(unittest.TestCase):
    """A tests lane run end to end through the check runner, the way the agent runs it."""

    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        for patch in (
            mock.patch.dict(os.environ, {"XDG_CACHE_HOME": folder.name, "CI_SCOPE_ACTIVITY": "1"}),
            mock.patch.dict(run.CURRENT, {"check": "project-tests", "command": ""}),  # the runner's own modules
        ):
            patch.start()
            self.addCleanup(patch.stop)

    def run_lane(self, named, commands, repository="Owner/Repo"):
        spec = Obj(id="project-tests", type="project-tests", params={"steps": named})
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            result = run._run_spec(spec, commands, self.root, run.run_command, run.StepPlan(repository, "tests", named))
        events = [json.loads(line.removeprefix("@@activity ")) for line in err.getvalue().splitlines() if "@@" in line]
        return result, [event for event in events if event.get("step") == "tests"]

    def test_the_total_is_known_from_the_start_once_every_step_has_run(self):
        named = [{"name": "unit", "runner": "node"}, {"name": "e2e", "runner": "node"}]
        commands = [printing("ok 1 - a", "ok 2 - b"), printing("ok 1 - c", code=1)]
        _, first = self.run_lane(named, commands)
        self.assertNotIn("total", first[0], "nothing is known on the very first run")
        _, second = self.run_lane(named, commands)
        self.assertEqual((second[0].get("current"), second[-1]["current"]), (None, 3))  # a burst shows its newest
        counted = [event for event in second if "current" in event]  # a step change shows "2/≈3 so far" instead
        self.assertEqual({(event["total"], event["approx"]) for event in counted}, {(3, True)})
        self.assertEqual(second[-1]["detail"], "e2e · node")

    def test_counts_are_kept_by_repository_lane_and_step_name_not_by_command_text(self):
        named = [{"name": "unit", "runner": "node"}]
        self.run_lane(named, [printing("ok 1 - a", "ok 2 - b", code=1)], repository="owner/repo")  # red is kept
        _, events = self.run_lane(named, [printing("ok 1 - a", "# a changed command")])
        self.assertEqual(events[0]["total"], 2)
        _, renamed = self.run_lane([{"name": "other name", "runner": "node"}], [printing("ok 1 - a")])
        self.assertNotIn("total", renamed[0])

    def test_a_step_that_never_really_ran_keeps_the_count_from_before(self):
        named = [{"name": "unit", "runner": "node"}]
        self.run_lane(named, [printing("ok 1 - a", "ok 2 - b")])
        self.run_lane(named, [printing("ok 1 - a", code=127)])
        self.run_lane(named, [printing("ok 1 - a", code=137)])
        _, events = self.run_lane(named, [printing()])
        self.assertEqual(events[0]["total"], 2)

    def test_a_listed_total_is_exact_and_the_check_reports_its_steps(self):
        named = [{"name": "core", "runner": "cargo"}, {"name": "version", "runner": "other"}]
        with mock.patch.object(sys.modules[run.StepPlan.__module__], "listed_count", return_value=2):
            self.run_lane(named, [printing("test a ... ok", "test b ... ok"), printing("bumped")])
            result, events = self.run_lane(named, [printing("test a ... ok", "test b ... ok"), printing("bumped")])
        counted = [event for event in events if "current" in event]
        self.assertEqual({(event.get("total"), event.get("approx")) for event in counted}, {(2, None)})
        self.assertEqual((result["status"], result["detail"]), ("passed", "2 tests passed"))

    def test_the_plan_never_outlives_its_check(self):
        self.run_lane([{"name": "unit", "runner": "node"}], [printing("ok 1 - a")])
        self.assertIsNone(run.ACTIVE["plan"])


if __name__ == "__main__":
    unittest.main()
