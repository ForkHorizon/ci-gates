"""Added test-file lines that stop tests from running: skip, focus and expected-failure markers, early exits."""

from __future__ import annotations

import re
from pathlib import Path

from collections.abc import Callable

try:
    from workflow_progress.added_lines import added_lines
except ModuleNotFoundError:
    from ..workflow_progress.added_lines import added_lines

SKIP_MARKERS = re.compile(
    r"\.skip\(|\b(?:xit|xdescribe|xtest)\(|@Disabled\b"  # allow-skip: the rule's own pattern
    r"|\bt\.Skip(?:Now|f)?\(|pytest\.mark\.skip|@unittest\.skip|XCTSkip\b"  # allow-skip: the rule's own pattern
    r"|#\[ignore\b|#\[cfg\(any\(\)\)\]"
    # Focus and expected-failure forms skip every other test or let a broken one pass just the same.
    r"|\.(?:only|todo|skipIf|disabled)\(|\bxfail\b|\bskipTest\(|\bSkipTest\b|[\[,]\s*Ignore\b"
)
EARLY_EXIT = re.compile(r"^\s*(?:return;?|(?:sys|process)\.exit\(.*)\s*$")
CONTROL = re.compile(r"^\s*\}?\s*(?:if|elif|else|for|while|switch|case|default|catch|except|try|finally|with|do)\b")
FUNCTION = re.compile(r"\b(?:def|func|function)\b|=>")
ALLOW = re.compile(r"allow-skip:\s*\S")


def _exits_test_body(lines: list[str], index: int) -> bool:
    """A bare `return` / `sys.exit(` / `process.exit(` whose enclosing block is a function, not an `if` or a loop:
    an early exit that skips the rest of the test without removing a line."""
    if not EARLY_EXIT.match(lines[index]):
        return False
    indent = len(lines[index]) - len(lines[index].lstrip())
    # ponytail: indentation finds the enclosing block; a multi-line signature or one-line `if x: return` is missed.
    for line in reversed(lines[:index]):
        if line.strip() and len(line) - len(line.lstrip()) < indent:
            return not CONTROL.match(line) and bool(FUNCTION.search(line))
    return False


def skip_findings(
    root: Path, revisions: tuple[str, str, str], is_test: Callable[[str], bool], modified: set[str]
) -> list[tuple[str, str, str]]:
    """(path:line, rule id, message) of skip markers added to test files and of early exits added to the body of a
    test in an existing (`modified`) test file."""
    found = []
    for path, numbers in added_lines(root, *revisions).items():
        if not is_test(path):
            continue
        lines = (root / path).read_text(encoding="utf-8", errors="replace").splitlines()
        for number in sorted(numbers):
            line = lines[number - 1] if number <= len(lines) else ""
            if ALLOW.search(line):
                continue
            if SKIP_MARKERS.search(line):
                found.append((f"{path}:{number}", "test-skip-added", "a skip marker was added to a test"))
            elif path in modified and number <= len(lines) and _exits_test_body(lines, number - 1):
                found.append(
                    (f"{path}:{number}", "test-early-exit-added", "an early exit was added to an existing test")
                )
    return found
