"""The test count a run of a step had last time on this machine: the live count's total for runners that announce
none. A check's typed steps are remembered by repository, lane and step name (so editing a command keeps it) after
every finished run; a bare command (`remembered_total`) by its text and directory after a passing run."""

from __future__ import annotations

import json
import os
import sys
import tempfile
from pathlib import Path


def _totals_file() -> Path:
    return Path(os.environ.get("XDG_CACHE_HOME") or Path.home() / ".cache") / "ci-scope" / "test-totals.json"


def _totals() -> dict[str, int]:
    try:
        data = json.loads(_totals_file().read_text())
    except (OSError, ValueError):
        return {}
    return data if isinstance(data, dict) else {}


def _key(command: list[str], cwd: Path) -> str:
    return f"{cwd.resolve()}\0{json.dumps(command)}"


def remembered_total(command: list[str], cwd: Path) -> int | None:
    """How many tests this command counted on its last passing run here: the total for runners that announce none
    (node, go, swift, xcodebuild), so the live count reads "n/total" instead of a bare number that only grows."""
    value = _totals().get(_key(command, cwd))
    return value if isinstance(value, int) and value > 0 else None


def remember_total(command: list[str], cwd: Path, done: int) -> None:
    remember_count(_key(command, cwd), done)


def step_key(repository: str, lane: str, name: str) -> str:
    return "step\0" + json.dumps([repository.lower(), lane, name])


def remembered_count(key: str) -> int | None:
    """How many tests the step counted on its last finished run here, 0 included; None when it never ran."""
    value = _totals().get(key)
    return value if isinstance(value, int) and not isinstance(value, bool) and value >= 0 else None


def remember_count(key: str, done: int) -> None:
    # ponytail: one JSON file, last writer wins; two gates finishing at once may lose one total (costs only "/total").
    path, totals = _totals_file(), _totals()
    if totals.get(key) == done:
        return
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        with tempfile.NamedTemporaryFile("w", dir=path.parent, delete=False, suffix=".tmp") as file:
            try:
                file.write(json.dumps({**totals, key: done}))
                file.flush()
                os.replace(file.name, path)  # a crash mid-write never leaves a broken file that would lose every total
            finally:
                Path(file.name).unlink(missing_ok=True)
    except OSError as error:  # a missing total only costs the "/total" part of the live count
        print(f"CI Scope: test total not saved: {error}", file=sys.stderr)
