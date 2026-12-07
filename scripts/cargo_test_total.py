"""How many tests a `cargo test` command will run, asked before it runs, so its live count has one fixed total.

cargo announces each test binary's tests only when that binary starts. Listing them first (`-- --list`) builds the
same targets with the same flags and environment, so the real run that follows compiles nothing again.
"""

from __future__ import annotations

import os
import re
import shlex
import signal
import subprocess
import tempfile
from pathlib import Path

try:
    from check_commands import tracked
    from ci_scope_activity import ASSIGNMENT, SHELL_SETUP, MarkerTail
except ModuleNotFoundError:
    from .check_commands import tracked
    from .ci_scope_activity import ASSIGNMENT, SHELL_SETUP, MarkerTail

CARGO_TEST = re.compile(r"\bcargo\s+(?:\+\S+\s+)?test\b[^&|;]*")
LISTED = re.compile(r"^(\d+) tests?, (\d+) benchmarks?$", re.MULTILINE)
SHELLS = {"sh", "bash", "zsh"}
TIMEOUT_SECONDS = 1_800


def listing_script(command: list[str]) -> str | None:
    """The shell script that lists the tests `command` would run, or None when it runs no cargo test or when
    something other than setup (cd, export, NAME=value) comes before it and would run twice."""
    if len(command) > 1 and Path(command[0]).name == "cargo" and command[1] == "test":
        script = shlex.join(command)
    elif len(command) == 3 and Path(command[0]).name in SHELLS and command[1] == "-c":
        found = CARGO_TEST.search(command[2])
        if not found:
            return None
        for segment in re.split(r"&&|\|\||;", command[2][: found.start()]):
            words = segment.split()
            if words and words[0] not in SHELL_SETUP and not ASSIGNMENT.match(words[0]):
                return None
        script = command[2][: found.end()].rstrip()
    else:
        return None
    return script + (" --list" if "--" in script.split() else " -- --list")


def listed_total(command: list[str], cwd: Path, env: dict[str, str]) -> int | None:
    """The number of tests the cargo test in `command` will run (benches included: test mode runs them once).

    Only while the CI Scope agent listens; None when there is no cargo test or the listing fails. The listing's
    build progress is relayed like the command's own."""
    script = listing_script(command)
    if os.environ.get("CI_SCOPE_ACTIVITY") != "1" or script is None:
        return None
    with tempfile.TemporaryFile() as progress, MarkerTail(progress.fileno()), tempfile.TemporaryFile() as listing:
        try:
            process = subprocess.Popen(
                ["/bin/sh", "-c", script], cwd=cwd, env=env, stdout=listing, stderr=progress, start_new_session=True
            )
            with tracked(process):
                code = process.wait(TIMEOUT_SECONDS)
        except subprocess.TimeoutExpired:
            os.killpg(process.pid, signal.SIGKILL)
            process.wait()
            return None
        except OSError:
            return None
        listing.seek(0)
        found = LISTED.findall(listing.read().decode("utf-8", errors="replace"))
    return sum(int(tests) + int(benches) for tests, benches in found) if code == 0 and found else None
