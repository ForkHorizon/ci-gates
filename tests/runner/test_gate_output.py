"""Tests for what the runner reports from the output of the gates' own scripts, and that other checks are read as before."""

import unittest
from pathlib import Path
from types import SimpleNamespace

from scripts import ci_scope_run as run
from scripts.ci_runner.ci_scope_adapters import GATE_SCRIPTS

MAKEFILE = "Makefile  high  runner-config-changed  test runner configuration changed\n"
EDIT = "my app/tests/x.test.ts  high  test-modified  existing test file has removed or changed lines\n"


def result(check_type: str, output: str, code: int = 1) -> dict:
    """What the runner reports for a failed check of this type; its id is the project's own name for it."""
    return run._run_spec(
        SimpleNamespace(id="mine", type=check_type), [["x"]], Path(), lambda command, cwd: (code, output)
    )


class RunnerTests(unittest.TestCase):
    def test_the_check_type_decides_how_the_output_is_read(self):
        for check_type in GATE_SCRIPTS:
            with self.subTest(check_type=check_type):
                output = MAKEFILE if check_type == "test-protection" else "Makefile:1  no-any  c\n"
                self.assertIn("(+1 more)", result(check_type, output + "h  r  cut\n")["detail"])

    def test_a_progress_line_of_another_check_is_always_dropped(self):
        marker = '::ci-scope-progress:: {"detail": "t.py::test[Makefile  high  runner-config-changed  x]"} '
        failed = result("python-pytest", marker + "\nboom\n::ci-scope-progress:: not json\n")
        self.assertEqual(failed["excerpt"], "boom")

    def test_a_test_log_that_quotes_a_gate_line_keeps_its_cause(self):
        cause = "AssertionError: 'Makefile  high  runner-config-changed  x' != ''\n"
        for check_type in ("project-tests", "python-pytest", "web-test"):
            with self.subTest(check_type=check_type):
                failed = result(check_type, MAKEFILE + "Makefile:1  no-any  x\n" + cause)
                self.assertTrue(failed["unstructured"])
                self.assertIn("AssertionError", failed["excerpt"])

    def test_only_runner_config_changes_are_deferred_for_any_path(self):
        self.assertTrue(result("test-protection", MAKEFILE + "my app/" + MAKEFILE)["deferred"])
        self.assertNotIn("deferred", result("test-protection", MAKEFILE + EDIT))
        self.assertNotIn("deferred", result("test-protection", MAKEFILE + "gh  test-modified  cut\n"))
        self.assertNotIn("deferred", result("test-protection", ""))
        renamed = '::ci-scope-progress:: {"a": "/a.py  high  test-renamed  renamed to b"}\n'
        self.assertNotIn("deferred", result("test-protection", MAKEFILE + renamed))
        crashed = result(
            "test-protection", "test-protection: denied: 'x  high  runner-config-changed  y/Cargo.toml'\n", 2
        )
        self.assertNotIn("deferred", crashed)
        self.assertTrue(crashed["unstructured"])
        for name in ("Cargo.toml:1", "Cargo.toml  high"):
            hidden = f"{name}  runner-config-changed  y.test.ts  high  test-modified  c\n"
            self.assertNotIn("deferred", result("test-protection", MAKEFILE + hidden))


if __name__ == "__main__":
    unittest.main()
