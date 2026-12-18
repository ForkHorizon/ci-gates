"""Tests for listing a cargo test run's tests up front, so its live count has one fixed total."""

import os
import stat
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts.step_tracking import cargo_test_total as total

LISTING = "a: test\nb: test\n\n2 tests, 0 benchmarks\nc: test\n\n1 test, 1 benchmark\n"


class ListingScriptTests(unittest.TestCase):
    def test_the_cargo_test_of_a_command_is_listed_with_its_own_flags(self):
        cases = {
            ("cargo", "test", "--workspace"): "cargo test --workspace -- --list",
            ("/bin/sh", "-c", "cargo test --workspace --all-targets && npm ci"): (
                "cargo test --workspace --all-targets -- --list"
            ),
            ("/bin/sh", "-c", "export A=1 && cd crates && RUST_LOG=x cargo test -- --test-threads=1"): (
                "export A=1 && cd crates && RUST_LOG=x cargo test -- --test-threads=1 --list"
            ),
        }
        for command, script in cases.items():
            self.assertEqual(total.listing_script(list(command)), script)

    def test_no_listing_without_cargo_test_or_when_real_work_would_run_twice(self):
        for command in (
            ["cargo", "clippy"],
            ["/bin/sh", "-c", "swift test"],
            ["/bin/sh", "-c", "npm ci && cargo test"],
            ["python3", "-m", "pytest"],
        ):
            self.assertIsNone(total.listing_script(command))


class ListedTotalTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.bin = Path(folder.name)
        self.env = {"PATH": f"{self.bin}:/usr/bin:/bin"}

    def fake_cargo(self, body):
        cargo = self.bin / "cargo"
        cargo.write_text("#!/bin/sh\n" + body)
        cargo.chmod(cargo.stat().st_mode | stat.S_IEXEC)

    def listed(self, listening="1"):
        with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": listening}):
            return total.listed_total(["cargo", "test"], self.bin, self.env)

    def test_sums_every_binary_tests_and_benches(self):
        self.fake_cargo(f"printf {LISTING!r}\n")
        self.assertEqual(self.listed(), 4)

    def test_nothing_when_not_listened_to_or_the_listing_fails(self):
        self.fake_cargo(f"printf {LISTING!r}\n")
        self.assertIsNone(self.listed(listening="0"))
        self.fake_cargo("echo 'error: could not compile' >&2; exit 101\n")
        self.assertIsNone(self.listed())


if __name__ == "__main__":
    unittest.main()
