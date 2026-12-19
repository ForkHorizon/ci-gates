"""Ignore-path matching shared by code-linter and duplicate-blocks, so one owner pattern means the same in both."""

from __future__ import annotations

import fnmatch
from collections.abc import Sequence


def normalize_ignore_pattern(pattern: str) -> tuple[str, bool]:
    normalized = pattern.strip().replace("\\", "/")
    if normalized.startswith(("./", ".\\")):
        normalized = normalized[2:]
    normalized = normalized.removeprefix("/")
    is_directory = normalized.endswith("/")
    return normalized.rstrip("/"), is_directory


def matches_ignore_pattern(relative_path: str, pattern: str) -> bool:
    parts = relative_path.split("/")
    basename = parts[-1]
    normalized, is_directory = normalize_ignore_pattern(pattern)
    if not normalized:
        return False
    if is_directory and "/" not in normalized:
        return normalized in parts
    if is_directory:
        return relative_path.startswith(f"{normalized}/") or fnmatch.fnmatch(relative_path, f"**/{normalized}/*")
    if "/" not in normalized:
        return any(part == normalized for part in parts) or fnmatch.fnmatch(basename, normalized)
    return fnmatch.fnmatch(relative_path, normalized) or fnmatch.fnmatch(relative_path, f"**/{normalized}")


def should_ignore(relative_path: str, patterns: Sequence[str]) -> bool:
    return any(matches_ignore_pattern(relative_path, pattern) for pattern in patterns)
