"""Tests for asking a runner how many tests a step will run: a real listing, a fake tool, a time limit."""

import os
import stat
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts.step_tracking import step_listing as listing


class ListedCountTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.env = {"PATH": f"{self.root}:/usr/bin:/bin"}

    def tool(self, name, body):
        path = self.root / name
        path.write_text("#!/bin/sh\n" + body)
        path.chmod(path.stat().st_mode | stat.S_IEXEC)

    def listed(self, runner, command, listening="1"):
        with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": listening}):
            return listing.listed_count(runner, command, self.root, self.env)

    def test_the_listing_runs_and_is_counted_only_while_the_agent_listens(self):
        self.tool("cargo", 'test "$3" = --list && printf "a: test\\n\\n1 test, 0 benchmarks\\n"\n')
        self.assertEqual(self.listed("cargo", "cargo test"), 1)
        self.assertIsNone(self.listed("cargo", "cargo test", listening="0"))

    def test_a_failed_listing_gives_no_total(self):
        self.tool("cargo", 'printf "2 tests, 0 benchmarks\\n"; exit 101\n')
        self.assertIsNone(self.listed("cargo", "cargo test"))

    def test_pytest_collecting_nothing_is_zero_tests_not_a_failure(self):
        self.tool("pytest", 'echo "no tests collected in 0.01s"; exit 5\n')
        self.assertEqual(self.listed("pytest", "pytest"), 0)
        self.tool("pytest", 'echo "3 tests collected"; exit 5\n')
        self.assertIsNone(self.listed("pytest", "pytest"))

    def test_a_listing_that_runs_too_long_is_stopped(self):
        self.tool("cargo", 'sleep 3; printf "1 test, 0 benchmarks\\n"\n')
        with mock.patch.object(listing, "TIMEOUT_SECONDS", 0.3):
            self.assertIsNone(self.listed("cargo", "cargo test"))

    def test_unittest_discovery_is_loaded_with_the_same_arguments_and_nothing_runs(self):
        tests = self.root / "suite"
        tests.mkdir()
        marker = self.root / "ran"
        (tests / "test_a.py").write_text(
            "import unittest\n"
            "class A(unittest.TestCase):\n"
            f"    def test_x(self): open({str(marker)!r}, 'w').close()\n"
            "    def test_y(self): pass\n"
        )
        (tests / "other_b.py").write_text("import unittest\nclass B(unittest.TestCase):\n    def test_z(self): pass\n")
        env = {**self.env, "PATH": f"{Path(sys.executable).parent}:/usr/bin:/bin"}
        with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": "1"}):
            count = listing.listed_count("unittest", f"{sys.executable} -m unittest discover -s suite", self.root, env)
        self.assertEqual(count, 2)
        self.assertFalse(marker.exists(), "listing must not run a test")


if __name__ == "__main__":
    unittest.main()
