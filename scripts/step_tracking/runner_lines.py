"""What test runners print about their tests: one line per finished test, or the summary that closes a run."""

from __future__ import annotations

import re

# One finished test per matching line, whatever the runner: (runner name, pattern of a finished test).
FINISHED = (
    ("cargo test", re.compile(r"^test \S.* \.\.\. (?:ok|FAILED|ignored)\b")),
    ("go test", re.compile(r"^--- (?:PASS|FAIL|SKIP): ")),  # indented lines are subtests
    ("unittest", re.compile(r"^\S.* \.\.\. (?:ok|FAIL|ERROR|skipped\b|expected failure|unexpected success)")),
    ("xcodebuild", re.compile(r"^Test [Cc]ase '.*' (?:passed|failed|skipped)")),
    # Not issues, not the run's summary. "━" is a pass with a known issue.
    ("swift test", re.compile(r"^[✔✘━] Test (?!run with ).* (?:passed|failed) after |^➜ Test .* skipped")),
    ("node test", re.compile(r"^(?:ok|not ok) \d+ - |^[✔✖﹣⚠] .* \(\d[\d.]*ms\)")),  # not eslint's "✖ 2 problems (0"
)
# Of those, the tests that did not run or whose result does not count: Rust #[ignore], go t.Skip, unittest skips
# and expected failures, XCTSkip, swift disabled tests and known issues, node skip and todo (its spec reporter puts
# "# SKIP", "# TODO" or the reason after the duration). A line that ends in a result (a docstring said "... ignored")
# is no skip. They finish the run's count but are not passed tests.
SKIPPED = re.compile(
    r" \.\.\. (?:ignored|skipped|expected failure)\b(?!.* \.\.\. (?:ok|FAILED|FAIL|ERROR)$)|^--- SKIP: "
    r"|^Test [Cc]ase '.*' skipped|^[➜━] Test |^(?:not )?ok \d+ - .* # (?:SKIP|TODO)\b|^[﹣⚠] "
    r"|^[✔✖] .* \(\d[\d.]*ms\) # "
)


def finished_runner(line: str) -> str | None:
    """The runner whose finished test `line` reports, or None."""
    return next((runner for runner, pattern in FINISHED if pattern.match(line)), None)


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
