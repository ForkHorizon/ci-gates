"""Tests for the edges of steps: what a listing refuses, how counts read across steps, numbers out of range."""

import os
import time
from pathlib import Path
from unittest import mock

from scripts.step_tracking import remembered_total as remembered
from scripts.step_tracking import step_listing as listing
from scripts.step_tracking import step_plan
from tests.runner.test_step_safety import PLAN_MODULE, StepLane, printing


class ListingShapeTests(StepLane):
    def test_a_redirect_pipe_comment_or_background_after_the_runner_is_not_listed(self):
        out = Path("/tmp/x.json")
        for command in (
            "go test ./... 2>&1",
            "pytest -q 2>&1 | tail",
            "pytest -q | tail -5",
            "pytest -q  # fast",
            "cargo test --workspace 2>&1",
            "cargo test > log.txt",
            "set -o pipefail && xcodebuild -scheme A test 2>&1 | xcpretty",
            "cargo test &",
            "go test -run TestA ./...",
            "go test -json ./...",
        ):
            runner = command.split()[0] if command.split()[0] != "set" else "xcodebuild"
            self.assertIsNone(listing.listing_script(runner, command, out), command)

    def test_a_subshell_or_a_fallback_after_the_runner_is_still_listed(self):
        out = Path("/tmp/x.json")
        self.assertEqual(
            listing.listing_script("cargo", "(cargo test)", out),
            "(cargo test -- --list)",
        )
        self.assertEqual(
            listing.listing_script("cargo", "cargo test || true", out),
            "cargo test -- --list",
        )
        self.assertEqual(
            listing.listing_script("go", "go test ./... && echo done", out),
            "go test ./... -list .",
        )

    def test_go_output_without_a_single_test_name_is_not_a_total_of_zero(self):
        self.assertIsNone(listing.parse_listing("go", '{"Action":"output"}\nok  example 0.1s\n', Path("/x")))
        self.assertEqual(
            listing.parse_listing("go", "ok  \texample\t0.1s\n?   \tother\t[no test files]\n", Path("/x")),
            0,
        )
        self.assertEqual(
            listing.parse_listing("go", "TestA\nExampleB\nok  \texample\t0.1s\n", Path("/x")),
            2,
        )

    def test_only_setup_may_come_before_the_runner(self):
        out = Path("/tmp/x.json")
        for command in (
            "FOO=1 ./scripts/deploy.sh && cargo test",
            "export A=$(./bump.sh); cargo test",
            "cd `./where.sh` && go test ./...",
            "./start-server.sh & pytest -q",
            "cd x | ./evil.sh; pytest",
            "cargo test \\\n  --workspace",
            "go test ./... -run=TestA",
            "go test --run TestA ./...",
            "go test -test.run=TestA ./...",
            "go test -skip TestB ./...",
            "swift test --filter Core",
            "xcodebuild -scheme A -only-testing:ATests/B test",
        ):
            runner = next(word for word in ("cargo", "go", "pytest", "swift", "xcodebuild") if word in command)
            self.assertIsNone(listing.listing_script(runner, command, out), command)
        for command, runner in (
            ("cd web && FOO=1 npx vitest run", "vitest"),
            ("export A=1 B=2; cargo test", "cargo"),
            ("set -o pipefail && source .venv/bin/activate && pytest", "pytest"),
            ("RUSTFLAGS=-Dwarnings cargo test --workspace", "cargo"),
        ):
            self.assertIsNotNone(listing.listing_script(runner, command, out), command)

    def test_what_a_listing_leaves_in_the_background_is_killed(self):
        late = self.root / "late"
        script = f"(sleep 1; touch {late}) & echo '2 tests listed'"
        with mock.patch.object(listing, "listing_script", return_value=script):
            self.assertEqual(listing.listed_count("unittest", "x", self.root, dict(os.environ)), 2)
        time.sleep(1.5)
        self.assertFalse(late.exists())


class StepEdgeTests(StepLane):
    def remembered(self, name):
        return remembered.remembered_count(remembered.step_key("o/r", "tests", name))

    def test_a_bare_commands_build_bar_during_its_listing_is_not_a_test_count(self):
        seen = []

        def listed(runner, command, cwd, env, counter=None):
            seen.append(PLAN_MODULE.CURRENT["command"])

        with mock.patch.object(PLAN_MODULE, "listed_count", side_effect=listed):
            self.run_lane([{"name": "tests", "runner": "other"}], [printing("ok")])
        self.assertEqual(seen, [""])

    def test_a_finished_step_counts_exactly_what_it_ran(self):
        plan = step_plan.StepPlan("o/r", "tests", [{"name": "v"}, {"name": "a"}, {"name": "b"}], [None, 5, 9])
        plan.listed = [False, False, False]
        plan.end(0, 0)
        self.assertEqual(plan.total(), 14, "a step that ran no tests no longer hides the total")
        plan.index = 1
        plan.end(0, 3)
        self.assertEqual((plan.total(), plan.approx()), (12, True))
        plan.index = 2
        plan.end(0, 9)
        self.assertEqual((plan.total(), plan.approx()), (12, False))

    def test_a_green_run_that_counted_nothing_keeps_the_count(self):
        named = [{"name": "unit", "runner": "gradle"}]
        self.run_lane(named, [printing("ok 1 - a", "ok 2 - b")])
        self.run_lane(named, [printing("> Task :app:test UP-TO-DATE")])
        self.assertEqual(self.remembered("unit"), 2)
        self.run_lane([{"name": "version", "runner": "other"}], [printing("bumped")])
        self.assertEqual(self.remembered("version"), 0, "a step that never has tests is remembered as 0")

    def test_a_listed_step_that_prints_no_count_is_not_fewer_than_expected(self):
        named = [{"name": "unit", "runner": "node"}, {"name": "go", "runner": "go"}]
        with mock.patch.object(PLAN_MODULE, "listed_count", side_effect=[None, 3]):
            result, _ = self.run_lane(named, [printing("ok 1 - a"), printing("ok  \tpkg\t0.1s")])
        self.assertEqual(result["detail"], "1 tests passed")

    def test_a_runner_total_out_of_range_is_not_adopted(self):
        marker = '::ci-scope-progress::{"step":"pytest","current":1,"total":9007199254740993}'
        _, events = self.run_lane([{"name": "py", "runner": "other"}], [printing(marker)])
        self.assertNotIn(9007199254740993, [event.get("total") for event in events])
        self.assertNotIn(9007199254740993, [event.get("current") for event in events])


if __name__ == "__main__":
    import unittest

    unittest.main()
