"""Shared stdout progress marker for CI Scope's local log tailer.

Prints a `::ci-scope-progress::` line, following the same GitHub Actions
workflow-command convention (`::error::`, `::notice::`, `::group::`) already
used by these scripts. GitHub Actions ignores unrecognized command names, so
this is harmless noise there and meaningful only to the broker tailing the
job's local log file.
"""

import argparse
import json
import os
import re
from collections.abc import Iterable
from pathlib import Path

SCHEMA_VERSION = 1
MAX_TEXT_LENGTH = 200
MAX_INTEGER = 1_000_000
_REDACTED = "[REDACTED]"
_REDACTED_PATH = "[REDACTED_PATH]"

_SECRET_PATTERNS = (
    re.compile(r"(?i)\b(?:bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}"),
    re.compile(
        r"(?i)\b(?:token|secret|password|passwd|credential|api[_-]?key|access[_-]?key|private[_-]?key)\b"
        r"\s*[:=]\s*[^\s,;]+"
    ),
    re.compile(r"\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16})\b"),
    re.compile(r"\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b"),
    re.compile(r"(?i)\bhttps?://[^/\s:@]+:[^@\s]+@"),
)
_ABSOLUTE_PATH_PATTERN = re.compile(r"(?i)file:///[^\s,;]+|(?<![\w:/])/[^\s,;]+|[A-Za-z]:[\\/][^\s,;]+|\\\\[^\s,;]+")


def format_github_command(
    command: str,
    *,
    properties: Iterable[tuple[str, object]] = (),
    data: object = "",
) -> str:
    """Format a workflow command while escaping all dynamic fields."""
    encoded_properties = ",".join(f"{name}={escape_github_property(str(value))}" for name, value in properties)
    prefix = f"::{command}"
    if encoded_properties:
        prefix += f" {encoded_properties}"
    return f"{prefix}::{escape_github_data(str(data))}"


def escape_github_data(value: str) -> str:
    return _escape_github(value, property_value=False)


def escape_github_property(value: str) -> str:
    return _escape_github(value, property_value=True)


def _escape_github(value: str, *, property_value: bool) -> str:
    escaped = []
    for character in value:
        codepoint = ord(character)
        if character == "%":
            escaped.append("%25")
        elif character == "\r":
            escaped.append("%0D")
        elif character == "\n":
            escaped.append("%0A")
        elif property_value and character == ",":
            escaped.append("%2C")
        elif property_value and character == ":":
            escaped.append("%3A")
        elif 0xDC80 <= codepoint <= 0xDCFF:
            escaped.append(f"%{codepoint - 0xDC00:02X}")
        elif codepoint < 0x20 or 0x7F <= codepoint <= 0x9F:
            escaped.append(f"%{codepoint:02X}")
        else:
            escaped.append(character)
    return "".join(escaped)


class ProgressContractError(ValueError):
    """Raised when a progress marker cannot be represented safely."""


def redact(value, *, field, limit=MAX_TEXT_LENGTH):
    if not isinstance(value, str):
        raise ProgressContractError(f"{field} must be a string")

    redacted = value
    for pattern in _SECRET_PATTERNS:
        redacted = pattern.sub(_REDACTED, redacted)
    redacted = _ABSOLUTE_PATH_PATTERN.sub(_REDACTED_PATH, redacted)
    return redacted[:limit]


def _validate_integer(value, *, field):
    if type(value) is not int or value < 0 or value > MAX_INTEGER:
        raise ProgressContractError(f"{field} must be a non-negative bounded integer")
    return value


def progress(step, current=None, total=None, detail=None):
    step = redact(step, field="step")
    if not step.strip():
        raise ProgressContractError("step must not be empty")

    if current is not None:
        current = _validate_integer(current, field="current")
    if total is not None:
        total = _validate_integer(total, field="total")
    if current is not None and total is not None and current > total:
        raise ProgressContractError("current must not be greater than total")

    payload = {"step": step}
    if current is not None:
        payload["current"] = current
    if total is not None:
        payload["total"] = total
    if detail is not None:
        payload["detail"] = redact(detail, field="detail")
    payload["version"] = SCHEMA_VERSION
    print(
        format_github_command("ci-scope-progress", data=f" {json.dumps(payload)}"),
        flush=True,
    )


def each(step, items, label=str):
    """Yields `items`, reporting "n of total" about 20 times on the way, only while the CI Scope agent listens."""
    items = list(items)
    if os.environ.get("CI_SCOPE_ACTIVITY") != "1":
        yield from items
        return
    every = max(1, len(items) // 20)
    for index, item in enumerate(items, start=1):
        if index == 1 or index % every == 0 or index == len(items):
            progress(step, current=index, total=len(items), detail=Path(label(item)).name)
        yield item


def main(argv=None):
    parser = argparse.ArgumentParser(description="Emit a CI Scope live-progress marker.")
    parser.add_argument("--step", required=True)
    parser.add_argument("--current", type=int)
    parser.add_argument("--total", type=int)
    parser.add_argument("--detail")
    args = parser.parse_args(argv)
    try:
        progress(args.step, current=args.current, total=args.total, detail=args.detail)
    except ProgressContractError as error:
        parser.error(str(error))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
