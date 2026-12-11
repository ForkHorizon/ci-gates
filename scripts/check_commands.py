"""The process groups of the commands a check run started, so stopping the run stops them too.

Each check command runs in its own session (so a runaway one can be killed without its gate), which also puts it out of
reach of whoever stops the gate: the CI Scope agent's group kill, or Ctrl-C in a terminal. A stopped gate therefore
kills these groups itself before it exits; otherwise a cancelled job leaves `cargo test` and the like running.
"""

from __future__ import annotations

import os
import signal
import subprocess
from collections.abc import Iterator
from contextlib import contextmanager, suppress
from typing import Any

RUNNING: set[int] = set()  # process group ids (each command leads its own session)
STOP_SIGNALS = (signal.SIGTERM, signal.SIGHUP, signal.SIGINT)
# A command exists before its pid is in RUNNING. A stop signal that arrives in between is kept here and acted on
# once the pid is registered. (Blocking the signals instead would hand the blocked mask down to the command.)
STARTING = {"on": False, "signal": 0}


@contextmanager
def started(command: list[str], **options: Any) -> Iterator[subprocess.Popen]:
    """Starts `command` in its own session and keeps it registered for as long as the block runs."""
    STARTING["on"] = True
    try:
        process = subprocess.Popen(command, start_new_session=True, **options)
        RUNNING.add(process.pid)
    finally:
        STARTING["on"] = False
        if STARTING["signal"]:
            stop_all(STARTING["signal"])
    try:
        yield process
    finally:
        RUNNING.discard(process.pid)


def stop_all(signum: int, _frame: object = None) -> None:
    """Kills every running command's group, then ends the gate with the usual 128+signal status."""
    if STARTING["on"]:
        STARTING["signal"] = signum
        return
    for group in list(RUNNING):
        with suppress(ProcessLookupError, PermissionError):
            os.killpg(group, signal.SIGKILL)
    raise SystemExit(128 + signum)


def stop_with_the_gate() -> None:
    """Installs stop_all for the signals that stop a gate. Only for the CLI process, never inside tests or imports."""
    for signum in STOP_SIGNALS:
        signal.signal(signum, stop_all)
