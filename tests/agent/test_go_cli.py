"""Keep the Go implementation's behavior tests in the repository test gate."""

import subprocess
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]


class GoCLITests(unittest.TestCase):
    def test_go_cli_package(self):
        subprocess.run(["go", "test", "./..."], cwd=ROOT, check=True, timeout=120)
