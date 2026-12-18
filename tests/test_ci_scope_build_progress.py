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
from scripts.step_tracking import ci_scope_activity as activity
from scripts import ci_scope_run as run


def events(action):
    err = io.StringIO()
    with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": "1"}, clear=True), contextlib.redirect_stderr(err):
        action()
    return [json.loads(line.removeprefix("@@activity ")) for line in err.getvalue().splitlines()]


class StepTests(unittest.TestCase):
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
            ("/bin/sh", "-c", "FOO=1 cargo test"): "cargo test",
            ("/bin/sh", "-c", "RUST_LOG=x cargo test && npm test"): "cargo test",
            ("/bin/sh", "-c", "(cd web && npm test)"): "npm test",
            ("/bin/sh", "-c", "env A=1 go test ./..."): "go test",
            ("sh", "-c", 'cd "$0" && exec "$@"', ".", "go", "vet", "./..."): "go vet",
            ("python3", "-c", "print('x')"): "python",
            (): "command",
        }
        for command, label in cases.items():
            self.assertEqual(activity.command_label(list(command)), label)

    def test_command_position_is_step_text_and_the_bar_counts_only_what_the_command_reports(self):
        def go():
            activity.command_step("rust", 2, 3, ["cargo", "clippy"])
            activity.emit(
                activity.marker_event("rust", {"step": "cargo build", "current": 4, "total": 9, "detail": "a"})
            )
            activity.command_step("t", 1, 1, ["x"])
            activity.emit(activity.marker_event("t", {"step": "pytest", "current": 1, "total": 2}))

        got = events(go)
        self.assertEqual(got[0], {"check": "rust", "state": "running", "step": "cargo clippy 2/3"})
        self.assertEqual(
            got[1],
            {
                "check": "rust",
                "state": "running",
                "step": "cargo clippy 2/3",
                "current": 4,
                "total": 9,
                "detail": "cargo build · a",
            },
        )
        self.assertEqual(got[2], {"check": "t", "state": "running", "step": "x"})
        self.assertEqual(got[3], {"check": "t", "state": "running", "step": "pytest", "current": 1, "total": 2})

    def test_details_sent_to_the_server_are_redacted(self):
        activity.CURRENT["command"] = ""
        event = activity.marker_event("c", {"step": "x", "detail": "cc token=abc123 /Users/me/secret.c"})
        self.assertNotIn("abc123", event["detail"])
        self.assertNotIn("/Users/me", event["detail"])

    def test_the_last_item_is_always_reported(self):
        out = io.StringIO()
        with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": "1"}), contextlib.redirect_stdout(out):
            list(_progress.each("scan", [f"f{n}" for n in range(45)]))
        self.assertEqual(activity.parse_marker(out.getvalue().splitlines()[-1])["current"], 45)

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


class BuildProgressTests(unittest.TestCase):
    def test_compilers_report_n_of_total_and_file_names(self):
        cargo = "    Building [=====>      ] 45/120: serde, tokio(build)       "
        self.assertEqual(
            activity.building(cargo),
            {"step": "cargo build", "current": 45, "total": 120, "detail": "serde, tokio(build)"},
        )
        self.assertEqual(  # SwiftPM's total grows while it builds: only the file
            activity.building("[12/240] Compiling Core /Users/me/repo/Sources/Core/A.swift"),
            {"step": "swift build", "detail": "Compiling Core A.swift"},
        )
        xcode = "SwiftCompile normal arm64 /Users/me/repo/App/View.swift (in target 'App' from project 'App')"
        self.assertEqual(activity.building(xcode), {"step": "xcodebuild", "detail": "View.swift"})
        objc = "CompileC /d/Build/obj/A.o /Users/me/repo/App/A.m normal arm64 objective-c com.apple.compilers.llvm"
        self.assertEqual(activity.building(objc), {"step": "xcodebuild", "detail": "A.m"})
        for other in ("warning: unused", "[1/4] Resolving packages...", "[12/40] Building CXX object a.o"):
            self.assertIsNone(activity.building(other))

    def test_redrawn_bar_lines_are_dropped_from_kept_output(self):
        text = "    Building [=> ] 0/6: a" + " " * 150 + "\rerror[E0308]: mismatched\r\nnext\n"
        self.assertEqual(activity.without_redraws(text), "error[E0308]: mismatched\r\nnext\n")

    def test_an_endless_line_does_not_grow_the_reader(self):
        with tempfile.TemporaryFile() as sink:
            sink.write(b"x" * 200_000)
            sink.flush()
            tail = activity.MarkerTail(sink.fileno())
            tail._read()
            self.assertLessEqual(len(tail.pending), activity.MAX_PENDING)

    def test_cargo_bar_redrawn_with_carriage_returns_is_relayed(self):
        bar = "    Building [==>   ] 1/3: a\r    Building [====> ] 2/3: b\r"
        script = f"import sys, time; sys.stdout.write({bar!r}); sys.stdout.flush(); time.sleep(1.5)"

        def go():
            run.CURRENT.update(check="rust-quality", command="")
            run.run_command([sys.executable, "-c", script], Path(tempfile.gettempdir()))

        got = events(go)
        self.assertEqual(got[-1]["current"], 2)
        self.assertEqual(got[-1]["detail"], "b")

    def test_a_runner_without_a_total_counts_against_its_last_passing_run(self):
        script = "import sys\nfor n in range(3): print(f'ok {n + 1} - t{n}', flush=True)\nsys.exit(int(sys.argv[1]))"

        def last_total(cache, code):
            def go():
                os.environ["XDG_CACHE_HOME"] = cache
                run.CURRENT.update(check="project-tests", command="")
                run.run_command([sys.executable, "-c", script, str(code)], Path(cache))

            return events(go)[-1].get("total")

        with tempfile.TemporaryDirectory() as cache:
            got = [last_total(cache, code) for code in (1, 0, 0)]
            self.assertEqual(got, [None, None, 3], "a failed run is not remembered; a passing one is the next total")

    def test_cargo_is_asked_for_its_bar_only_while_listened_to(self):
        with mock.patch.dict(os.environ, {"CI_SCOPE_ACTIVITY": "1"}, clear=True):
            self.assertEqual(activity.listen_env(["cargo"], {})["CARGO_TERM_PROGRESS_WHEN"], "always")
        with mock.patch.dict(os.environ, {}, clear=True):
            self.assertEqual(activity.listen_env(["cargo"], {}), {})


if __name__ == "__main__":
    unittest.main()
