"""A foreign executable appearing during a build must survive installation."""

import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts import install_hooks


class InstallOwnershipTests(unittest.TestCase):
    def test_foreign_destination_created_during_build_is_preserved(self):
        with tempfile.TemporaryDirectory() as directory:
            hooks = Path(directory) / "hooks"

            def build(args, **_kwargs):
                (hooks / "ci-scope").write_text("foreign executable", encoding="utf-8")
                Path(args[args.index("-o") + 1]).write_bytes(b"ci-scope-managed-hook")
                return subprocess.CompletedProcess(args, 0)

            with (
                mock.patch.object(install_hooks.subprocess, "run", side_effect=build),
                self.assertRaises(install_hooks.InstallError),
            ):
                install_hooks.install_agent_cli(hooks, hooks, hooks / "missing")
            self.assertEqual((hooks / "ci-scope").read_text(encoding="utf-8"), "foreign executable")
            self.assertEqual(list(hooks.iterdir()), [hooks / "ci-scope"])
