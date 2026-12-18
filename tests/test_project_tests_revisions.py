"""A project's tests command sees the base and head commits it checks."""

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))
from ci_runner.ci_scope_adapters import commands_for
from ci_scope_run import run_command

BASE, HEAD = "a" * 40, "b" * 40


def _check(command):
    return type(
        "Check", (), {"type": "project-tests", "workdir": ".", "config": None, "params": {"command": command}}
    )()


class ProjectTestsRevisionTests(unittest.TestCase):
    def test_the_command_sees_base_and_head_and_its_text_is_unchanged(self):
        command = 'test "$CI_SCOPE_BASE_SHA" = ' + BASE + ' && test "$CI_SCOPE_HEAD_SHA" = ' + HEAD
        with mock.patch.dict(os.environ, {}), tempfile.TemporaryDirectory() as directory:
            commands = commands_for(_check(command), Path(directory), Path(directory), (BASE, HEAD))
            self.assertEqual(commands, [["/bin/sh", "-c", command]])
            code, output = run_command(commands[0], Path(directory))
        self.assertEqual(code, 0, output)

    def test_other_checks_do_not_set_them(self):
        check = type("Check", (), {"type": "rust-quality", "workdir": ".", "config": None, "params": {}})()
        with mock.patch.dict(os.environ, {}, clear=True), tempfile.TemporaryDirectory() as directory:
            commands_for(check, Path(directory), Path(directory), (BASE, HEAD))
            self.assertNotIn("CI_SCOPE_BASE_SHA", os.environ)

    def test_a_worker_subprocess_passes_them_on(self):
        script = "import os; print(os.environ.get('CI_SCOPE_BASE_SHA'))"
        with mock.patch.dict(os.environ, {}), tempfile.TemporaryDirectory() as directory:
            commands_for(_check("true"), Path(directory), Path(directory), (BASE, HEAD))
            out = subprocess.run([sys.executable, "-c", script], capture_output=True, text=True, check=True).stdout
        self.assertEqual(out.strip(), BASE)


if __name__ == "__main__":
    unittest.main()
