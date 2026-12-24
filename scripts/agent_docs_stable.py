"""Keep AGENTS.md and CLAUDE.md free of volatile facts so the prompt prefix stays stable and cacheable."""

from __future__ import annotations

import argparse
import re
import sys
from dataclasses import dataclass
from pathlib import Path

try:
    from _progress import each
    from workflow_progress.added_lines import added_lines
    from workflow_progress.git_paths import is_regular_file, repo_files
except ModuleNotFoundError:
    from ._progress import each
    from .workflow_progress.added_lines import added_lines
    from .workflow_progress.git_paths import is_regular_file, repo_files

DOC_NAMES = {"agents.md", "claude.md"}
ALLOW = re.compile(r"allow-volatile:\s*(?!-->)(\S.*?)\s*(?:-->|$)")
RULES = (
    ("no-date", r"\b20\d{2}-\d{2}-\d{2}\b|\b\d{1,2}\.\d{1,2}\.20\d{2}\b", "dates go stale; link to a dated source"),
    (
        "no-updated-marker",
        r"(?i)\b(?:last\s+updated|updated\s+on|as\s+of|current(?:ly)?\s+status)\b",
        "'as of'/'last updated' markers make the file change on every edit",
    ),
    ("no-commit-sha", r"\b[0-9a-f]{40}\b", "commit SHAs change constantly; reference a branch or tag"),
    ("no-pr-number", r"(?i)\b(?:pr|pull request|issue)\s*#\d+\b", "PR and issue numbers belong in git history"),
)


@dataclass(frozen=True)
class Finding:
    path: str
    line: int
    rule_id: str
    message: str


def scan_text(text: str, selected: set[int] | None = None) -> list[tuple[int, str, str]]:
    findings = []
    for number, line in enumerate(text.splitlines(), start=1):
        if selected is not None and number not in selected:
            continue
        allow = ALLOW.search(line)
        if allow and allow.group(1):
            continue
        findings.extend((number, rule, message) for rule, pattern, message in RULES if re.search(pattern, line))
    return findings


def check(root: Path, mode: str, *revisions: str, files: Path | None = None) -> list[Finding]:
    """`revisions` are added_lines' git mode, base and head."""
    root = root.resolve()
    additions = added_lines(root, *revisions) if mode == "new" else {}
    names = [
        name
        for name in repo_files(root, files)
        if Path(name).name.lower() in DOC_NAMES
        and (mode == "all" or additions.get(name))
        and is_regular_file(root, name)
    ]
    results = []
    for relative in each("docs", names):
        selected = additions[relative] if mode == "new" else None
        text = (root / relative).read_text(encoding="utf-8", errors="replace")
        results.extend(Finding(relative, number, rule, message) for number, rule, message in scan_text(text, selected))
    return results


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, required=True)
    parser.add_argument("--mode", choices=("new", "all"), default="new")
    parser.add_argument("--git-mode", choices=("worktree", "committed"), default="worktree")
    parser.add_argument("--base", default="HEAD~1")
    parser.add_argument("--head", default="HEAD")
    parser.add_argument("--files", type=Path, help="NUL-separated git file list; without it the gate asks git.")
    args = parser.parse_args(argv)
    try:
        findings = check(args.root, args.mode, args.git_mode, args.base, args.head, files=args.files)
    except (OSError, RuntimeError) as error:
        print(f"agent-docs-stable: {error}", file=sys.stderr)
        return 2
    for finding in findings:
        print(f"{finding.path}:{finding.line}  {finding.rule_id}  {finding.message}")
    return int(bool(findings))


if __name__ == "__main__":
    raise SystemExit(main())
