"""What a check's command is told and what is kept of its output: progress switched on, redrawn bars dropped."""

from __future__ import annotations

import os
from pathlib import Path


def without_redraws(text: str) -> str:
    """Output without the progress lines a tool redrew in place (cargo's build bar ends each with a bare \r):
    of each line only what follows its last bare \r. Linear, so one endless line cannot stall it."""
    if "\r" not in text:
        return text
    lines = []
    for line in text.split("\n"):
        crlf = line.endswith("\r")
        lines.append(line[: -1 if crlf else None].rsplit("\r", 1)[-1] + ("\r" if crlf else ""))
    return "\n".join(lines)


def listen_env(command: list[str], env: dict[str, str]) -> dict[str, str]:
    """Makes the tools a command runs report progress: pytest "test n of total", cargo its build bar."""
    if os.environ.get("CI_SCOPE_ACTIVITY") != "1":
        return env
    env.setdefault("CARGO_TERM_PROGRESS_WHEN", "always")  # also when the output is a file, not a terminal
    env.setdefault("CARGO_TERM_PROGRESS_WIDTH", "200")
    if any("pytest" in part for part in command):
        env["CI_SCOPE_PYTEST_PROGRESS"] = "1"
        env["PYTEST_ADDOPTS"] = f"{env.get('PYTEST_ADDOPTS', '')} -p ci_scope_pytest_progress".strip()
        env["PYTHONPATH"] = os.pathsep.join(
            filter(None, [str(Path(__file__).resolve().parents[1]), env.get("PYTHONPATH")])
        )
    return env


# Repository-location variables git sets for a hook (`git rev-parse --local-env-vars`). Inherited by a check, they
# point every `git` call in it at the hook's repository instead of the check's own working directory.
GIT_LOCATION_VARS = (
    "GIT_ALTERNATE_OBJECT_DIRECTORIES",
    "GIT_COMMON_DIR",
    "GIT_DIR",
    "GIT_GRAFT_FILE",
    "GIT_IMPLICIT_WORK_TREE",
    "GIT_INDEX_FILE",
    "GIT_INTERNAL_SUPER_PREFIX",
    "GIT_NO_REPLACE_OBJECTS",
    "GIT_OBJECT_DIRECTORY",
    "GIT_PREFIX",
    "GIT_REPLACE_REF_BASE",
    "GIT_SHALLOW_FILE",
    "GIT_WORK_TREE",
)


def check_env(command: list[str]) -> dict[str, str]:
    """This process's env without git's hook location variables; its tools report progress when listened to."""
    return listen_env(command, {key: value for key, value in os.environ.items() if key not in GIT_LOCATION_VARS})
