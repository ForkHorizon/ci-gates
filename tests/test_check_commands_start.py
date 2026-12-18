"""Tests that a stop signal arriving while a check command is being started still stops that command."""

import os
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from contextlib import suppress
from pathlib import Path

from scripts.step_tracking import check_commands as commands

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
# A gate whose Popen is followed at once by the agent's cancel: the command exists, the gate has not registered it yet.
GATE = """
import os, signal, subprocess, sys
from pathlib import Path
sys.path.insert(0, {scripts!r})
from step_tracking import check_commands
from step_tracking.cargo_test_total import listed_total
from ci_scope_run import run_command

real_popen = subprocess.Popen


def popen_then_stop(*args, **kwargs):
    process = real_popen(*args, **kwargs)
    Path({pidfile!r}).write_text(str(process.pid))
    os.kill(os.getpid(), signal.SIGTERM)
    return process


def stop_then_fail(*args, **kwargs):
    os.kill(os.getpid(), signal.SIGTERM)
    raise OSError("cannot start")


subprocess.Popen = {popen}
check_commands.stop_with_the_gate()
folder = Path({folder!r})
{call}
"""
RUN = 'run_command(["sleep", "60"], folder)'
LIST = 'listed_total(["cargo", "test"], folder, dict(os.environ, PATH=str(folder) + os.pathsep + os.environ["PATH"]))'


def alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


class StopWhileStartingTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)
        self.pidfile = self.folder / "child.pid"
        cargo = self.folder / "cargo"  # a cargo that never ends by itself, for the listing
        cargo.write_text("#!/bin/sh\nexec sleep 60\n")
        cargo.chmod(0o755)
        self.addCleanup(self.stop_child)

    def stop_child(self) -> None:
        """Kills what a gate left behind, also when the gate hung and the test failed before looking."""
        if self.pidfile.is_file() and self.pidfile.read_text().strip():
            self.kill(int(self.pidfile.read_text()))

    def gate(self, call: str, popen: str = "popen_then_stop") -> int:
        script = GATE.format(
            scripts=str(SCRIPTS), pidfile=str(self.pidfile), folder=str(self.folder), popen=popen, call=call
        )
        env = {**os.environ, "CI_SCOPE_ACTIVITY": "1", "XDG_CACHE_HOME": str(self.folder)}
        return subprocess.run(
            [sys.executable, "-c", script], env=env, stderr=subprocess.DEVNULL, timeout=30, check=False
        ).returncode

    def assert_child_stopped(self):
        child = int(self.pidfile.read_text())
        self.addCleanup(self.kill, child)  # an orphan this test found must not outlive it
        deadline = time.monotonic() + 5
        while alive(child) and time.monotonic() < deadline:
            time.sleep(0.05)
        self.assertFalse(alive(child), "the command outlived the gate that was stopped while starting it")

    @staticmethod
    def kill(group: int) -> None:
        with suppress(ProcessLookupError, PermissionError):
            os.killpg(group, signal.SIGKILL)

    def test_a_stop_between_start_and_registration_kills_the_check_command(self):
        self.assertEqual(self.gate(RUN), 128 + signal.SIGTERM)
        self.assert_child_stopped()

    def test_a_stop_between_start_and_registration_kills_the_cargo_listing(self):
        self.assertEqual(self.gate(LIST), 128 + signal.SIGTERM)
        self.assert_child_stopped()

    def test_a_stop_while_a_command_fails_to_start_still_stops_the_gate(self):
        # Without this the gate would report the failed start (127) and go on to its next check.
        self.assertEqual(self.gate(RUN, popen="stop_then_fail"), 128 + signal.SIGTERM)


class StartedTests(unittest.TestCase):
    def test_a_command_is_registered_in_its_own_session_while_it_runs_and_dropped_after(self):
        with commands.started(["sleep", "60"]) as process:
            self.addCleanup(process.wait)
            self.addCleanup(process.kill)
            self.assertIn(process.pid, commands.RUNNING)
            self.assertEqual(os.getsid(process.pid), process.pid)
            self.assertFalse(commands.STARTING["on"])
        self.assertNotIn(process.pid, commands.RUNNING)

    def test_a_command_that_cannot_start_leaves_nothing_held_or_registered(self):
        before = set(commands.RUNNING)
        with self.assertRaises(OSError), commands.started([str(Path(__file__).parent / "no-such-command")]):
            pass
        self.assertEqual(commands.STARTING, {"on": False, "signal": 0})
        self.assertEqual(commands.RUNNING, before)


if __name__ == "__main__":
    unittest.main()
