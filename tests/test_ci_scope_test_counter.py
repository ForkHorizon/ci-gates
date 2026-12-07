"""Tests for the generic test-runner counter in ci_scope_activity."""

import unittest

from scripts.ci_scope_activity import TestCounter


def feed_all(lines):
    counter = TestCounter()
    return [counter.feed(line) for line in lines]


class TestCounterTests(unittest.TestCase):
    def test_cargo_counts_the_whole_run_against_the_listed_total(self):
        lines = [
            "     Running unittests src/main.rs (target/debug/deps/cp-7818)",
            "running 2 tests",
            "test a ... ok",
            "test b ... ok",
            "     Running tests/it.rs (target/debug/deps/it-49bd)",
            "running 1 test",
            "test c ... ok",
            "   Doc-tests cp",
            "running 1 test",
            "test src/lib.rs - f (line 3) ... ok",
        ]
        counter = TestCounter(4)
        got = [item for item in (counter.feed(line) for line in lines) if item]
        self.assertEqual(
            [(item["current"], item["total"], item["detail"]) for item in got],
            [(1, 4, "main.rs"), (2, 4, "main.rs"), (3, 4, "it.rs"), (4, 4, "doc-tests cp")],
        )

    def test_without_a_listed_total_cargo_shows_the_count_alone_never_a_per_binary_total(self):
        got = feed_all(["running 1 test", "test a ... ok", "running 5 tests", "test b ... ok"])
        self.assertEqual([item for item in got if item][-1], {"step": "cargo test", "current": 2})

    def test_runners_without_a_total_show_only_the_count(self):
        lines = {
            "go test": "--- PASS: TestX (0.00s)",
            "unittest": "test_x (m.C) ... ok",
            "xcodebuild": "Test Case '-[A b]' passed (0.1 seconds).",
            "node test": "ok 1 - foo",
            "swift test": "✔ Test bar() passed after 0.1 seconds.",
        }
        for runner, line in lines.items():
            with self.subTest(runner):
                self.assertEqual(feed_all([line])[0], {"step": runner, "current": 1})

    def test_swift_testing_counts_each_test_once(self):
        lines = [
            "✘ Test foo() recorded an issue at A.swift:3:5: Expectation failed",
            "✘ Test foo() failed after 0.01 seconds with 1 issue.",
            "✔ Test bar() passed after 0.01 seconds.",
            "✘ Test run with 2 tests failed after 0.02 seconds with 1 issue.",
        ]
        self.assertEqual([item["current"] for item in feed_all(lines) if item], [1, 2])

    def test_indented_subtests_are_not_counted(self):
        self.assertEqual(feed_all(["    --- PASS: TestX/sub (0.00s)", "    ok 1 - nested"]), [None, None])

    def test_other_output_is_ignored(self):
        self.assertEqual(feed_all(["....  [ 10%]", "Compiling foo", ""]), [None, None, None])
