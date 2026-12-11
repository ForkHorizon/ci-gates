"""The summary line that closes a vitest or pytest run, read as test counts."""

from __future__ import annotations

import re

# Runners counted from the summary that closes their run, because they print no line per test when their output
# is not a terminal. vitest: "Tests  5 failed | 9 passed | 2 skipped (16)". pytest: "== 2 passed, 1 skipped in 0.01s ==".
VITEST_SUMMARY = re.compile(r"^Tests\s+(?P<parts>\d+ \w+.*)\((?P<count>\d+)\)$")
PYTEST_SUMMARY = re.compile(r"^(?P<parts>\d+ [a-z]+[a-z, \d]*) in \d[\d.]*s(?: \([\d:]+\))?$")
RESULT = re.compile(r"(\d+) ([a-z]+(?: [a-z]+)*)")
PYTEST_RAN, PYTEST_SKIPPED = {"passed", "failed", "xpassed"}, {"skipped", "xfailed"}
COLOR = re.compile(r"\x1b\[[0-9;]*m")
MAX_SUMMARY = 400  # no summary is longer; a longer line would only cost the patterns above time


def summary(line: str) -> tuple[str, int, int] | None:
    """(runner, finished tests, how many of them were skipped) when `line` closes a vitest or pytest run."""
    plain = COLOR.sub("", line).strip("= \t")  # pytest pads its summary to the terminal's width
    if len(plain) > MAX_SUMMARY:
        return None
    found = VITEST_SUMMARY.match(plain)
    if found:  # whatever is neither passed nor failed (skipped, todo) did not run
        ran = sum(int(count) for count, label in RESULT.findall(found["parts"]) if label in {"passed", "failed"})
        return "vitest", int(found["count"]), max(0, int(found["count"]) - ran)
    found = PYTEST_SUMMARY.match(plain)
    if not found:
        return None
    counts = {label: int(count) for count, label in RESULT.findall(found["parts"])}
    skipped = sum(counts.get(label, 0) for label in PYTEST_SKIPPED)
    return "pytest", skipped + sum(counts.get(label, 0) for label in PYTEST_RAN), skipped
