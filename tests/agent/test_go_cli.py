"""Keep the Go implementation's behavior tests in the repository test gate."""

import subprocess
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
MAX_REPORTED_LINES = 60


def failure_lines(output: str) -> str:
    """go test's output without the passing packages, so the failing test is what the report shows."""
    lines = [line for line in output.splitlines() if not line.startswith(("ok ", "?   "))]
    return "\n".join(lines[-MAX_REPORTED_LINES:])


class GoCLITests(unittest.TestCase):
    def test_go_cli_package(self):
        # Captured: printed straight to the terminal, go's FAIL lines were lost from a check's clipped output tail.
        result = subprocess.run(
            ["go", "test", "./..."], cwd=ROOT, capture_output=True, text=True, timeout=120, check=False
        )
        if result.returncode != 0:
            self.fail("go test ./... failed:\n" + failure_lines(result.stdout + result.stderr))

    def test_failure_lines_drop_passing_packages(self):
        output = (
            "ok  \tx/a\t0.1s\n?   \tx/b\t[no test files]\n--- FAIL: TestX (0.6s)\n    x_test.go:9: bad\nFAIL\tx/c\t1s\n"
        )
        self.assertEqual(failure_lines(output), "--- FAIL: TestX (0.6s)\n    x_test.go:9: bad\nFAIL\tx/c\t1s")
