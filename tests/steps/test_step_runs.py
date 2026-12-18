"""Tests for how a step's run reads: which commands a listing trusts, pytest sessions, skips, odd runner output."""

import io
import os
import tempfile
import unittest
from contextlib import redirect_stderr
from pathlib import Path
from unittest import mock

from scripts.step_tracking import remembered_total as remembered
from scripts.step_tracking import step_counter as counting
from scripts.step_tracking import step_listing as listing
from scripts.step_tracking import step_plan
from tests.runner.test_step_safety import PLAN_MODULE, StepLane, printing

OUT = Path("/tmp/x.json")


class ListingRuleTests(unittest.TestCase):
    def test_the_runner_must_be_the_command_not_an_argument_of_another(self):
        for command, runner in (
            ('./ci.sh "cargo test"', "cargo"),
            ("bash -c 'pytest -q'", "pytest"),
            ("./scripts/with-db.sh go test ./...", "go"),
            ("cargo test -p a && cargo test -p b", "cargo"),  # a listing of the first only is not the step's total
            ("xcodebuild -scheme App clean test", "xcodebuild"),
            ("xcodebuild -scheme test-app archive", "xcodebuild"),
        ):
            self.assertIsNone(listing.listing_script(runner, command, OUT), command)
        for command, runner in (
            ("uv run --extra dev pytest -q -n 6 --dist loadfile", "pytest"),
            ("python3 -m pytest tests", "pytest"),
            ("npx vitest run", "vitest"),
            ("pnpm exec vitest run", "vitest"),
            ("env FOO=1 cargo test", "cargo"),
            ("python3 -m unittest discover -s tests", "unittest"),
        ):
            self.assertIsNotNone(listing.listing_script(runner, command, OUT), command)

    def test_a_launcher_may_not_hide_a_script_before_the_runner(self):
        for command, runner in (
            ("time ./ci.sh cargo test", "cargo"),
            ("python3 scripts/run_all.py --runner=pytest", "pytest"),
            ("env sh -c ./deploy.sh pytest", "pytest"),
            ("python3 -m scripts.wrapper pytest", "pytest"),
            ("pnpm test:vitest", "vitest"),
            ("npm run vitest", "vitest"),
            ("yarn vitest:unit", "vitest"),
            ("cd web && pnpm vitest run", "vitest"),  # pnpm, yarn and bun prefer a package.json script so named
            ("yarn vitest run", "vitest"),
            ("bun vitest run", "vitest"),
            ("pdm run pytest", "pytest"),
            ("xcodebuild -scheme App test -resultBundlePath out.xcresult", "xcodebuild"),
            ("pnpm -r exec vitest run", "vitest"),  # every package would write the one listing file
            ("npm exec --workspaces vitest run", "vitest"),
            ("npx vitest@3 run", "vitest"),
        ):
            self.assertIsNone(listing.listing_script(runner, command, OUT), command)
        for command, runner in (
            ("uv run --with pytest-cov pytest", "pytest"),
            ("nice -n 10 cargo test", "cargo"),
            ("env RUST_LOG=info cargo test", "cargo"),
            ("xcrun swift test", "swift"),
            ("pnpm exec vitest run", "vitest"),
            ("yarn dlx vitest run", "vitest"),
            ("bun x vitest run", "vitest"),
        ):
            self.assertIsNotNone(listing.listing_script(runner, command, OUT), command)

    def test_odd_but_honest_runner_output_still_counts(self):
        go = "TestA\nok  \tpkg\t0.1s\tcoverage: 50.0% of statements\n\tcoverage: 0.0% of statements\n"
        go += "\texample.com/m/empty\t\tcoverage: 0.0% of statements\n"
        self.assertEqual(listing.parse_listing("go", go, OUT), 1)
        swift = "Core.Suite/plain()\nCore.Suite/`with spaces`()\n"
        self.assertEqual(listing.parse_listing("swift", swift, OUT), 2)

    def test_only_the_listings_own_output_is_counted_not_its_warnings(self):
        script = "echo 'Package.swift:5:1: warning: deprecated' >&2; echo 'Core.Suite/a()'"
        listening = mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": "1"})
        scripted = mock.patch.object(listing, "listing_script", return_value=script)
        with tempfile.TemporaryDirectory() as folder, scripted, listening:
            self.assertEqual(listing.listed_count("swift", "swift test", Path(folder), dict(os.environ)), 1)

    def test_gradle_reports_one_folder_deeper_are_found(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            report = root / "android" / "libs" / "x" / "build" / "test-results" / "test" / "TEST-A.xml"
            report.parent.mkdir(parents=True)
            report.write_text('<testsuite name="A" tests="3" skipped="1">')
            self.assertEqual(counting.gradle_reports(root, 0), (3, 1))

    def test_a_failed_save_while_writing_leaves_no_temporary_file(self):
        with tempfile.TemporaryDirectory() as folder, mock.patch.dict(os.environ, {"XDG_CACHE_HOME": folder}):
            root = Path(folder)
            with (
                mock.patch.object(remembered.json, "dumps", side_effect=OSError("full")),
                redirect_stderr(io.StringIO()),
            ):
                remembered.remember_count("k", 1)
            self.assertEqual(list(root.rglob("*.tmp")), [])


class StepCountTests(StepLane):
    def test_a_second_pytest_session_in_one_step_adds_to_the_count(self):
        plan = step_plan.StepPlan("o/r", "tests", [{"name": "mixed", "runner": "other"}], [None], [False])
        counter = counting.StepCounter(plan, Path())
        counter.done = 300  # cargo tests earlier in the same step
        first = counter.marker({"step": "pytest", "current": 0, "total": 50})
        later = counter.marker({"step": "pytest", "current": 10, "total": 50})
        self.assertEqual((first.get("current"), later["current"]), (300, 310))
        self.assertEqual(plan.totals, [None], "a session's own total is not the whole step's")

    def test_pytests_total_is_the_steps_only_when_pytest_is_the_whole_step(self):
        for text, adopted in (
            ("python3 -m pytest tests", True),
            ("pytest tests/unit && pytest tests/integration", False),
            ("pytest && cargo test", False),
        ):
            plan = step_plan.StepPlan("o/r", "tests", [{"name": "s", "runner": "other"}], [300], [False])
            plan.commands = [["/bin/sh", "-c", text]]
            counting.StepCounter(plan, Path()).marker({"step": "pytest", "current": 0, "total": 200})
            self.assertEqual(plan.totals, [200] if adopted else [300], text)

    def test_vitest_skips_never_count_listed_or_not(self):
        plan = step_plan.StepPlan("o/r", "tests", [{"name": "web", "runner": "vitest"}], [10], [False])
        counter = counting.StepCounter(plan, Path())
        counter.feed(" \u2713 a.test.ts (12 tests | 2 skipped) 3ms")
        self.assertEqual(counter.tests_event()["current"], 10)
        plan.end(0, 12, 2)
        self.assertEqual(plan.done, 10)

    def test_a_total_announced_by_a_failed_listing_is_not_kept(self):
        def listed(runner, command, cwd, env, counter=None):
            counter.marker({"step": "pytest", "current": 0, "total": 7})  # then --collect-only fails: None

        with mock.patch.object(PLAN_MODULE, "listed_count", side_effect=listed):
            _, events = self.run_lane([{"name": "py", "runner": "pytest"}], [printing("ok 1 - a")])
        self.assertNotIn(7, [event.get("total") for event in events])

    def test_a_bare_command_is_listed_by_the_same_rules_as_a_cargo_step(self):
        seen = []

        def listed(runner, command, cwd, env, counter=None):
            seen.append((runner, command))

        with mock.patch.object(PLAN_MODULE, "listed_count", side_effect=listed):
            self.run_lane([{"name": "tests", "runner": "other"}], [["/bin/sh", "-c", "echo ok"]])
        self.assertEqual(seen, [("cargo", "echo ok")])

    def test_skipped_vitest_tests_do_not_jump_the_count_at_the_next_step(self):
        plan = step_plan.StepPlan("o/r", "tests", [{"name": "web", "runner": "vitest"}, {"name": "b"}], [4, 1])
        plan.listed = [True, False]
        plan.end(0, 5, 1)
        self.assertEqual((plan.done, plan.totals[0]), (4, 4))

    def test_a_marker_with_a_detail_that_is_not_text_is_harmless(self):
        plan = step_plan.StepPlan("o/r", "tests", [{"name": "a", "runner": "other"}], [None], [False])
        event = counting.StepCounter(plan, Path()).marker({"step": "x", "detail": 1, "current": 2})
        self.assertNotIn("detail", event)
        self.assertEqual(event["current"], 2)

    def test_a_slow_listing_gives_up_well_before_the_step_would(self):
        self.assertLessEqual(listing.TIMEOUT_SECONDS, 600)


if __name__ == "__main__":
    unittest.main()
