"""Concurrent CLI installations use independent build outputs."""

import subprocess
import tempfile
import threading
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest import mock

from scripts import install_hooks


class ConcurrentInstallTests(unittest.TestCase):
    def test_build_outputs_are_unique_and_cleaned_up(self):
        barrier = threading.Barrier(2)
        outputs = []

        def build(args, **_kwargs):
            output = Path(args[args.index("-o") + 1])
            outputs.append(output)
            output.write_bytes(b"ci-scope-managed-hook")
            barrier.wait(timeout=5)
            return subprocess.CompletedProcess(args, 0)

        with tempfile.TemporaryDirectory() as directory:
            hooks = Path(directory) / "hooks"
            with mock.patch.object(install_hooks.subprocess, "run", side_effect=build), ThreadPoolExecutor(2) as pool:
                futures = [
                    pool.submit(install_hooks.install_agent_cli, hooks, hooks, hooks / "missing") for _ in range(2)
                ]
                for future in futures:
                    future.result(timeout=10)
            self.assertEqual(len(set(outputs)), 2)
            self.assertEqual(list(hooks.iterdir()), [hooks / "ci-scope"])
