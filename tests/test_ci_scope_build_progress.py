"""Tests for the per-command step, compiler progress and file counts a running check reports."""

import contextlib
import io
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts import _progress
from scripts import ci_scope_activity as activity
from scripts import ci_scope_run as run


def events(action):
    err = io.StringIO()
    with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": "1"}, clear=True), contextlib.redirect_stderr(err):
        action()
    return [json.loads(line.removeprefix("@@activity ")) for line in err.getvalue().splitlines()]


class CommandLabelTests(unittest.TestCase):
    def test_labels_name_the_tool_not_its_paths(self):
        cases = {
            ("ruff", "check", "--config", "/x/ruff.toml", "."): "ruff check",
            ("sh", "-c", 'cd "$0" && exec "$@"', "/repo/agent", "go", "vet", "./..."): "go vet (agent)",
            ("/usr/bin/python3", "/g/scripts/swift-quality-gate.py", "--root", "/r", "--stage", "build"): (
                "swift-quality-gate build"
            ),
            ("/usr/bin/python3", "/g/scripts/file_roles.py", "--root", "/r"): "file_roles",
            ("python3", "-m", "pytest", "tests", "-q"): "pytest",
            ("node", "/r/node_modules/typescript/bin/tsc", "--noEmit"): "tsc",
            ("/r/node_modules/.bin/eslint", "."): "eslint",
            ("/bin/sh", "-c", "export DEVELOPER_DIR=/A && swift test && swift build"): "swift test",
            ("/bin/sh", "-c", "cargo test --workspace"): "cargo test",
            ("/bin/sh", "-c", "python3 -m pytest tests -q"): "pytest",
        }
        for command, label in cases.items():
            self.assertEqual(activity.command_label(list(command)), label)

    def test_count_only_when_a_check_runs_several_commands(self):
        got = events(
            lambda: (activity.command_step("go", 2, 4, ["go", "vet"]), activity.command_step("t", 1, 1, ["x"]))
        )
        self.assertEqual(got[0], {"check": "go", "state": "running", "step": "go vet", "current": 2, "total": 4})
        self.assertEqual(got[1], {"check": "t", "state": "running", "step": "x"})


class BuildProgressTests(unittest.TestCase):
    def test_compilers_report_n_of_total_and_file_names(self):
        cargo = "    Building [=====>      ] 45/120: serde, tokio(build)       "
        self.assertEqual(
            activity.building(cargo),
            {"step": "cargo build", "current": 45, "total": 120, "detail": "serde, tokio(build)"},
        )
        self.assertEqual(
            activity.building("[12/240] Compiling Core /Users/me/repo/Sources/Core/A.swift"),
            {"step": "swift build", "current": 12, "total": 240, "detail": "Compiling Core A.swift"},
        )
        xcode = "SwiftCompile normal arm64 /Users/me/repo/App/View.swift (in target 'App' from project 'App')"
        self.assertEqual(activity.building(xcode), {"step": "xcodebuild", "detail": "View.swift"})
        self.assertIsNone(activity.building("warning: unused"))

    def test_cargo_bar_redrawn_with_carriage_returns_is_relayed(self):
        bar = "    Building [==>   ] 1/3: a\r    Building [====> ] 2/3: b\r"
        script = f"import sys, time; sys.stdout.write({bar!r}); sys.stdout.flush(); time.sleep(1.5)"

        def go():
            run.CURRENT["check"] = "rust-quality"
            run.run_command([sys.executable, "-c", script], Path(tempfile.gettempdir()))

        got = events(go)
        self.assertEqual(got[-1]["current"], 2)
        self.assertEqual(got[-1]["detail"], "b")

    def test_cargo_is_asked_for_its_bar_only_while_listened_to(self):
        with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": "1"}, clear=True):
            self.assertEqual(activity.listen_env(["cargo"], {})["CARGO_TERM_PROGRESS_WHEN"], "always")
        with mock.patch.dict(os.environ, {}, clear=True):
            self.assertEqual(activity.listen_env(["cargo"], {}), {})


class EachTests(unittest.TestCase):
    def test_reports_about_twenty_times_and_only_when_listened_to(self):
        out = io.StringIO()
        with mock.patch.dict(os.environ, {}, clear=True), contextlib.redirect_stdout(out):
            self.assertEqual(list(_progress.each("scan", range(3))), [0, 1, 2])
        self.assertEqual(out.getvalue(), "")
        with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": "1"}), contextlib.redirect_stdout(out):
            items = list(_progress.each("scan", [f"/abs/src/f{n}.py" for n in range(100)]))
        marks = [activity.parse_marker(line) for line in out.getvalue().splitlines()]
        self.assertEqual(len(items), 100)
        self.assertEqual(len(marks), 21)
        self.assertEqual((marks[-1]["current"], marks[-1]["total"], marks[-1]["detail"]), (100, 100, "f99.py"))


if __name__ == "__main__":
    unittest.main()
