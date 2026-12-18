"""Tests for the generic test-runner counter in ci_scope_activity."""

import unittest

from scripts.step_tracking.ci_scope_activity import TestCounter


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

    def test_vitest_counts_its_whole_run_from_the_summary(self):
        lines = [
            "ok 1 - a",
            " \u276f tests/b.spec.ts (5 tests | 5 failed) 19ms",
            "     \u00d7 fails 3ms",
            "      Tests  5 failed | 9 passed (14)",
            "\x1b[2m      Tests \x1b[22m \x1b[1m\x1b[32m3 passed\x1b[39m\x1b[22m\x1b[90m (3)\x1b[39m",
            " Test Files  2 passed (2)",
        ]
        got = [item for item in feed_all(lines) if item]
        self.assertEqual(
            [(item["step"], item["current"]) for item in got], [("node test", 1), ("vitest", 15), ("vitest", 18)]
        )

    def test_node_failures_listed_again_at_the_end_are_not_counted_twice(self):
        lines = [
            "\u2716 a (0.2ms)",
            "\u2714 b (0.1ms)",
            "\u2139 tests 2",
            "\u2716 failing tests:",
            "",
            "test at tests/a.test.ts:1:1",
            "\u2716 a (0.2ms)",
            "  Error: x",
        ]
        self.assertEqual([item["current"] for item in feed_all(lines) if item], [1, 2])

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
