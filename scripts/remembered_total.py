"""The test count of a command's last passing run, the live count's total for runners that announce none."""

from __future__ import annotations

import json
import os
import sys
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
    # ponytail: one JSON file, last writer wins; checks of one machine run one at a time.
    totals = {**_totals(), _key(command, cwd): done}
    try:
        _totals_file().parent.mkdir(parents=True, exist_ok=True)
        _totals_file().write_text(json.dumps(totals))
    except OSError as error:  # a missing total only costs the "/total" part of the live count
        print(f"CI Scope: test total not saved: {error}", file=sys.stderr)
