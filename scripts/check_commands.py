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

RUNNING: set[int] = set()  # process group ids (each command leads its own session)
STOP_SIGNALS = (signal.SIGTERM, signal.SIGHUP, signal.SIGINT)


@contextmanager
def tracked(process: subprocess.Popen) -> Iterator[subprocess.Popen]:
    """Registers `process` (started with start_new_session=True) for as long as it runs."""
    RUNNING.add(process.pid)
    try:
        yield process
    finally:
        RUNNING.discard(process.pid)


def stop_all(signum: int, _frame: object = None) -> None:
    """Kills every running command's group, then ends the gate with the usual 128+signal status."""
    for group in list(RUNNING):
        with suppress(ProcessLookupError, PermissionError):
            os.killpg(group, signal.SIGKILL)
    raise SystemExit(128 + signum)


def stop_with_the_gate() -> None:
    """Installs stop_all for the signals that stop a gate. Only for the CLI process, never inside tests or imports."""
    for signum in STOP_SIGNALS:
        signal.signal(signum, stop_all)
