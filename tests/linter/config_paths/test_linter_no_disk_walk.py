"""When git cannot list a repository's files, code-linter and swift-quality stop instead of walking the disk."""

import contextlib
import importlib
import io
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
paths = importlib.import_module("code_linter.config.paths")
swift_paths = importlib.import_module("quality_gates.swift_quality_support")


class NoDiskWalkTests(unittest.TestCase):
    def setUp(self):
        env = mock.patch.dict(os.environ, {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"})
        env.start()
        self.addCleanup(env.stop)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        (self.root / "sub").mkdir()
        (self.root / "sub/a.swift").write_text("let a = 1\n", encoding="utf-8")

    def stops(self, module):
        error = io.StringIO()
        with (
            contextlib.redirect_stderr(error),
            mock.patch("os.walk", side_effect=AssertionError("the disk was walked")),
            self.assertRaises(SystemExit) as stopped,
        ):
            module.all_repo_paths(self.root)
        self.assertEqual(stopped.exception.code, 2)
        self.assertIn("::error::", error.getvalue())
        return error.getvalue()

    def test_a_repository_git_cannot_list_is_an_error(self):
        subprocess.run(["git", "init", "-q"], cwd=self.root, check=True)
        (self.root / ".git/index").write_bytes(b"not an index")
        self.assertIn("Unable to collect repository files", self.stops(paths))
        self.stops(swift_paths)

    def test_a_repository_git_refuses_is_an_error_too(self):
        subprocess.run(["git", "init", "-q"], cwd=self.root, check=True)
        (self.root / ".git/config").write_text("[broken\n", encoding="utf-8")
        self.stops(paths)
        self.root = self.root / "sub"
        self.stops(paths)

    def test_swift_quality_needs_a_git_repository(self):
        self.assertIn("not a git repository", self.stops(swift_paths))

    def test_code_linter_still_reads_a_folder_outside_git(self):
        self.assertEqual(paths.all_repo_paths(self.root), [self.root / "sub/a.swift"])


if __name__ == "__main__":
    unittest.main()
