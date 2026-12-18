"""Tests that stopping a gate also stops the check commands it started in their own sessions."""

import os
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parents[2] / "scripts"
GATE = """
import sys
from pathlib import Path
sys.path.insert(0, {scripts!r})
from step_tracking.check_commands import stop_with_the_gate
from ci_scope_run import run_command
stop_with_the_gate()
run_command(["/bin/sh", "-c", "echo $$ > {pidfile}; exec sleep 60"], Path({folder!r}))
"""


def alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


class StopTests(unittest.TestCase):
    def test_a_stopped_gate_kills_the_check_command_it_runs_in_another_session(self):
        with tempfile.TemporaryDirectory() as folder:
            pidfile = Path(folder) / "child.pid"
            script = GATE.format(scripts=str(SCRIPTS), pidfile=pidfile, folder=folder)
            gate = subprocess.Popen([sys.executable, "-c", script], start_new_session=True)
            deadline = time.monotonic() + 10
            while not (pidfile.is_file() and pidfile.read_text().strip()) and time.monotonic() < deadline:
                time.sleep(0.05)
            child = int(pidfile.read_text())
            self.assertTrue(alive(child))

            os.killpg(gate.pid, signal.SIGTERM)  # what the CI Scope agent does to a cancelled job's gate

            self.assertEqual(gate.wait(10), 128 + signal.SIGTERM)
            deadline = time.monotonic() + 5
            while alive(child) and time.monotonic() < deadline:
                time.sleep(0.05)
            self.assertFalse(alive(child), "the check command outlived its stopped gate")


if __name__ == "__main__":
    unittest.main()
