"""Tests for asking a typed step's runner how many tests it will run, before it runs."""

import tempfile
import unittest
from pathlib import Path

from scripts.step_tracking import step_listing as listing

OUT = Path("/t/out.json")


class ListingScriptTests(unittest.TestCase):
    def test_each_runner_is_listed_with_its_own_flags_and_the_setup_before_it(self):
        cases = {
            ("cargo", "cd core && cargo test --workspace --all-targets"): (
                "cd core && cargo test --workspace --all-targets -- --list"
            ),
            ("cargo", "cargo test -- --test-threads=1"): "cargo test -- --test-threads=1 --list",
            ("pytest", "uv run --extra dev pytest -q -n 6 --dist loadfile"): (
                "uv run --extra dev pytest -q -n 6 --dist loadfile --collect-only"
            ),
            ("pytest", 'export A=1; "$venv/bin/python" -m pytest tests -q'): (
                'export A=1; "$venv/bin/python" -m pytest tests -q --collect-only'
            ),
            ("unittest", "python3 -m unittest discover -s tests -p 'test_*.py' -q"): (
                "python3 -m ci_scope_unittest_list discover -s tests -p 'test_*.py' -q"
            ),
            ("vitest", "cd apps/web && npx vitest run tests/a.spec.ts"): (
                "cd apps/web && npx vitest list --json=/t/out.json tests/a.spec.ts"
            ),
            ("go", "go test -race ./..."): "go test -race ./... -list .",
            ("swift", "swift test --parallel"): "swift test --parallel --list-tests",
            ("xcodebuild", "xcodebuild -scheme App test -destination platform=macOS"): (
                "xcodebuild -scheme App test -destination platform=macOS -enumerate-tests -test-enumeration-style flat"
                " -test-enumeration-format json -test-enumeration-output-path /t/out.json"
            ),
        }
        for (runner, command), script in cases.items():
            with self.subTest(runner=runner, command=command):
                self.assertEqual(listing.listing_script(runner, command, OUT), script)

    def test_no_listing_when_the_runner_cannot_tell_or_real_work_comes_first(self):
        cases = [
            ("cargo", "./scripts/check-version.sh bump && cargo test"),
            ("vitest", "npm ci && npx vitest run"),
            ("pytest", "make deps; pytest"),
            ("cargo", "cargo clippy"),
            ("node", "node --test"),
            ("gradle", "./gradlew test"),
            ("other", "cargo test"),
            ("pytest", "python3 tools/pytest_helper.py"),
        ]
        for runner, command in cases:
            with self.subTest(command=command):
                self.assertIsNone(listing.listing_script(runner, command, OUT))


class ParseListingTests(unittest.TestCase):
    def test_counts_what_each_runner_lists(self):
        cases = {
            "cargo": "a: test\n\n2 tests, 0 benchmarks\n   Compiling x\n1 test, 1 benchmark\n",
            "pytest": "t.py::a\nt.py::b\n\n2/4 tests collected (2 deselected) in 0.1s\n",
            "go": "TestA\nTestB\nBenchmarkC\nExampleD\nok  \tpkg\t0.1s\n",
            "swift": "Building for debugging...\n[3/5] Compiling P a.swift\nP.A/testOne\nP.swiftTestingOne()\n",
            "unittest": "noise\n3 tests listed\n",
        }
        expected = {"cargo": 4, "pytest": 2, "go": 3, "swift": 2, "unittest": 3}
        for runner, text in cases.items():
            with self.subTest(runner):
                self.assertEqual(listing.parse_listing(runner, text, OUT), expected[runner])

    def test_pytest_says_how_many_however_quiet_it_is(self):
        self.assertEqual(listing.parse_listing("pytest", "==== 5 tests collected in 0.02s ====\n", OUT), 5)
        self.assertEqual(listing.parse_listing("pytest", "tests/a.py: 3\ntests/b.py: 4\n", OUT), 7)
        self.assertEqual(listing.parse_listing("pytest", "no tests collected in 0.01s\n", OUT), 0)
        self.assertIsNone(listing.parse_listing("pytest", "ERROR: file not found\n", OUT))
        self.assertIsNone(listing.parse_listing("cargo", "error: could not compile\n", OUT))

    def test_vitest_and_xcodebuild_are_read_from_their_file(self):
        with tempfile.TemporaryDirectory() as folder:
            out = Path(folder) / "o.json"
            out.write_text('[{"name": "a"}, {"name": "s > b"}]')
            self.assertEqual(listing.parse_listing("vitest", "", out), 2)
            out.write_text('{"values": [{"enabledTests": [{"identifier": "A/a()"}, {"identifier": "A/b()"}]}]}')
            self.assertEqual(listing.parse_listing("xcodebuild", "", out), 2)
            out.write_text("not json")
            self.assertIsNone(listing.parse_listing("vitest", "", out))
            self.assertIsNone(listing.parse_listing("xcodebuild", "", Path(folder) / "missing.json"))


if __name__ == "__main__":
    unittest.main()
