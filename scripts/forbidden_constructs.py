from __future__ import annotations

import argparse
import json
import re
import sys
from collections.abc import Iterable
from dataclasses import dataclass
from pathlib import Path

try:
    from _progress import each
    from workflow_progress.added_lines import added_lines
    from workflow_progress.git_paths import disk_spelling, repo_files, source_files
    from ci_policy.forbidden_rust_attributes import join_attributes
    from ci_policy.forbidden_rust_rules import RUST_RULES
    from ci_policy.forbidden_yaml_rules import YAML_RULES
    from ci_policy.source_comments import split_comments
except ModuleNotFoundError:
    from ._progress import each
    from .workflow_progress.added_lines import added_lines
    from .workflow_progress.git_paths import disk_spelling, repo_files, source_files
    from .ci_policy.forbidden_rust_attributes import join_attributes
    from .ci_policy.forbidden_rust_rules import RUST_RULES
    from .ci_policy.forbidden_yaml_rules import YAML_RULES
    from .ci_policy.source_comments import split_comments


@dataclass(frozen=True)
class Violation:
    path: str
    line: int
    rule_id: str
    message: str


@dataclass(frozen=True)
class ScanOptions:
    mode: str
    git_mode: str
    base: str
    head: str
    config: Path | None
    files: Path | None = None


RULES = {
    ".ts": [
        ("no-any", r":\s*any\b|\bas\s+any\b|<any>", "avoid explicit any"),
        (
            "no-ts-ignore",
            r"@ts-(?:ignore|nocheck)",
            "avoid TypeScript checking suppression",
        ),
        (
            "no-eslint-disable",
            r"eslint-disable(?:-next-line|-line)?\b",
            "eslint-disable needs a reason",
        ),
        (
            "no-empty-catch",
            r"catch(?:\s*\([^)]*\))?\s*\{\s*\}",
            "catch block must handle or explain the error",
        ),
    ],
    ".tsx": [],
    ".js": [],
    ".jsx": [],
    ".mjs": [],
    ".swift": [
        ("no-try-bang", r"\btry!", "avoid forced try"),
        ("no-force-cast", r"\bas!", "avoid forced casts"),
        (
            "no-swiftlint-disable",
            r"swiftlint:disable\b",
            "swiftlint:disable needs a reason",
        ),
        (
            "no-empty-catch",
            r"catch\s*\{\s*\}",
            "catch block must handle or explain the error",
        ),
    ],
    ".rs": RUST_RULES,
    ".go": [
        (
            "no-ignored-error",
            r"_\s*=\s*err\b|_\s*=\s*(?:os\.(?:Chdir|Mkdir|MkdirAll|Remove|RemoveAll|WriteFile)|json\.Unmarshal)\s*\(",
            "do not discard a known error result",
        ),
        ("no-nolint", r"//\s*nolint\b", "nolint needs an allow marker and reason"),
    ],
    ".py": [
        (
            "no-type-ignore",
            r"#\s*type:\s*ignore\b",
            "type: ignore needs an allow marker and reason",
        ),
        (
            "no-noqa",
            r"#\s*noqa\b",
            "noqa needs an allow marker and reason",
        ),
        ("bare-except", r"^\s*except\s*:", "catch a specific exception"),
        (
            "no-broad-except-pass",
            r"^\s*except\s+(?:Exception|BaseException|[^:]+)\s*:\s*pass\s*(?:#.*)?$",
            "do not silently ignore an exception",
        ),
    ],
}
RULES[".yml"] = YAML_RULES
RULES[".yaml"] = YAML_RULES
for extension in (".tsx", ".js", ".jsx", ".mjs"):
    RULES[extension] = RULES[".ts"]

MAX_SCAN_BYTES = 1_000_000
ALLOW = re.compile(r"allow-([a-z][a-z0-9-]*):\s*(.*)")
SUPPORTED = set(RULES)
EXCLUDED_PARTS = {"tests", "test", "fixtures", "node_modules", "vendor", "Pods", ".build"}


def scan_text(text: str, extension: str, added: set[int], *, mode: str = "new", rules=None) -> list[Violation]:
    lines = text.splitlines()
    code_lines, comments = split_comments(lines, extension.lower())
    selected = set(range(1, len(lines) + 1)) if mode == "all" else added
    if extension.lower() == ".rs":
        lines, comments, selected = join_attributes(lines, code_lines, comments, selected)
    findings = []
    for number in sorted(selected):
        if number < 1 or number > len(lines):
            continue
        line = lines[number - 1]
        marker = ALLOW.search(comments[number - 1])
        if marker and not marker.group(2).strip():
            findings.append(
                Violation(
                    "",
                    number,
                    "invalid-suppression",
                    f"allow-{marker.group(1)} needs a reason",
                )
            )
        for rule_id, pattern, message in _rules_for(extension.lower(), rules or {}):
            if not re.search(pattern, line) and not _empty_block(code_lines, number, rule_id, selected):
                continue
            marker = _allow_marker(comments, number, rule_id, findings)
            if not marker:
                findings.append(Violation("", number, rule_id, message))
    return list(dict.fromkeys(findings))


def _rules_for(extension: str, overrides: dict) -> list[tuple[str, str, str]]:
    replaced = {rule[0]: rule for rule in overrides.get(extension, [])}
    defaults = [replaced.pop(rule[0], rule) for rule in RULES.get(extension, [])]
    return defaults + list(replaced.values())


def _empty_block(lines: list[str], number: int, rule_id: str, selected: set[int]) -> bool:
    line = lines[number - 1].strip()
    result = False
    if rule_id == "no-empty-catch":
        if re.search(r"\bcatch(?:\s*\([^)]*\))?\s*\{\s*$", line):
            result = _neighbor_code_line(lines[number:]).strip() == "}"
        elif line == "}":
            previous = _neighbor_code_line(reversed(lines[: number - 1])).strip()
            result = bool(re.search(r"\bcatch(?:\s*\([^)]*\))?\s*\{\s*$", previous))
    elif rule_id == "no-broad-except-pass":
        header = r"except(?:\s+(?:Exception|BaseException|[^:]+))?\s*:\s*$"
        if re.match(header, line):
            result = line != "except:" and _neighbor_code_line(lines[number:]).strip() == "pass"
        elif re.match(r"pass(?:\s+#.*)?$", line):
            previous = _neighbor_code_line(reversed(lines[: number - 1]))
            result = previous.strip() != "except:" or number - 1 not in selected
            result = result and bool(
                re.match(header, previous.strip())
                and len(lines[number - 1]) - len(lines[number - 1].lstrip()) > len(previous) - len(previous.lstrip())
            )
    return result


def _neighbor_code_line(lines: Iterable[str]) -> str:
    return next(
        (line for line in lines if line.strip() and not line.lstrip().startswith(("#", "//"))),
        "",
    )


def _allow_marker(comments: list[str], number: int, rule_id: str, findings: list[Violation]) -> bool:
    for index in (number - 1, number - 2):
        if index < 0:
            continue
        match = ALLOW.search(comments[index])
        if match and match.group(1) == rule_id:
            if not match.group(2).strip():
                findings.append(
                    Violation(
                        "",
                        index + 1,
                        "invalid-suppression",
                        f"allow-{rule_id} needs a reason",
                    )
                )
            else:
                return True
    return False


def _config(path: Path | None) -> tuple[dict, list[str]]:
    if path is None or not path.is_file():
        return {}, []
    value = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(value, dict) or set(value) - {"overrides", "exclude"}:
        raise ValueError("config accepts only overrides and exclude")
    overrides = value.get("overrides", [])
    exclude = value.get("exclude", [])
    if (
        not isinstance(overrides, list)
        or not isinstance(exclude, list)
        or not all(isinstance(item, str) for item in exclude)
    ):
        raise ValueError("overrides and exclude must be arrays")
    rules = {}
    for item in overrides:
        if not isinstance(item, dict) or set(item) != {
            "extension",
            "id",
            "pattern",
            "message",
        }:
            raise ValueError("each override needs extension, id, pattern, and message")
        extension, rule_id, pattern, message = (item[key] for key in ("extension", "id", "pattern", "message"))
        if (
            not isinstance(extension, str)
            or not isinstance(rule_id, str)
            or not isinstance(pattern, str)
            or not isinstance(message, str)
            or extension not in SUPPORTED
            or not re.fullmatch(r"[a-z][a-z0-9-]{0,63}", rule_id)
            or len(pattern) > 200
            or not message.strip()
        ):
            raise ValueError("invalid forbidden-construct rule override")
        if len(rules.get(extension, [])) >= 100:
            raise ValueError("invalid forbidden-construct rule override")
        re.compile(pattern)
        rules.setdefault(extension, []).append((rule_id, pattern, message))
    return rules, exclude


def check(root: Path, options: ScanOptions) -> list[Violation]:
    root = root.resolve()
    rules, excludes = _config(options.config)
    additions = added_lines(root, options.git_mode, options.base, options.head) if options.mode == "new" else {}
    names = repo_files(root, options.files)
    if options.mode == "new":
        names = [name for name in names if additions.get(name)]
    results, spelled = [], disk_spelling(root)
    for relative in each("scan", source_files(root, names, SUPPORTED, EXCLUDED_PARTS)):
        path = root / relative
        if any(Path(spelled(relative)).match(pattern) for pattern in excludes):
            continue
        selected = additions.get(relative, set())
        if path.stat().st_size > MAX_SCAN_BYTES:
            results.append(Violation(relative, 1, "file-too-large", "file is too large to scan"))
        else:
            text = path.read_text(encoding="utf-8", errors="replace")
            found = scan_text(text, path.suffix, selected, mode=options.mode, rules=rules)
            results.extend(Violation(relative, item.line, item.rule_id, item.message) for item in found)
    return results


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="Find forbidden constructs in added source lines.")
    parser.add_argument("--root", type=Path, required=True)
    parser.add_argument("--mode", choices=("new", "all"), default="new")
    parser.add_argument("--git-mode", choices=("worktree", "committed"), default="worktree")
    parser.add_argument("--base", default="HEAD~1")
    parser.add_argument("--head", default="HEAD")
    parser.add_argument("--config", type=Path)
    parser.add_argument("--files", type=Path, help="NUL-separated git file list; without it the gate asks git.")
    args = parser.parse_args(argv)
    try:
        results = check(
            args.root,
            ScanOptions(args.mode, args.git_mode, args.base, args.head, args.config, args.files),
        )
    except (OSError, ValueError, RuntimeError) as error:
        print(f"forbidden-constructs: {error}", file=sys.stderr)
        return 2
    for result in results:
        print(f"{result.path}:{result.line}  {result.rule_id}  {result.message}")
    return int(bool(results))


if __name__ == "__main__":
    raise SystemExit(main())
