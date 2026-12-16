#!/usr/bin/env python3
"""Install the ci-scope hooks and instructions into the personal Claude Code and Codex settings, or remove them."""

from __future__ import annotations

import json
import os
import shlex
import stat
import tempfile
import time
from collections.abc import Callable
from pathlib import Path

BEGIN = "<!-- ci-scope:begin -->"
END = "<!-- ci-scope:end -->"
INSTRUCTIONS = (
    "Pull requests in ForkHorizon repositories are checked by CI Scope. After pushing, run `ci-scope wait` from the\n"
    "repository (Bash timeout 600000 ms) and act on its `next:` line. Never ask the user to watch a check or restart"
    " one; `ci-scope rerun` restarts it when the\n"
    "`next:` line allows. A FAILED verdict is fixed with a commit, not a rerun.\n"
)
# Claude Code accepts asyncRewake on PostToolUseFailure (checked in a real session, see the PR); if a later
# version refuses it, register that entry as `hook pushed --agent claude --record-only` with timeout 10 instead.
REWAKE_ON_FAILURE = True
CODEX_TRUST = "Codex runs new or changed hooks only after you trust them: open /hooks in Codex and review the ci-scope ones and any listed as changed."


class AgentHookError(RuntimeError):
    pass


def cli_path(home: Path) -> Path:
    return home / ".config/ci-scope/hooks/ci-scope"


def _handler(command: str, **extra: object) -> dict:
    return {"type": "command", "command": command, **extra}


def claude_hooks(cli: Path) -> dict[str, list[dict]]:
    base = shlex.quote(str(cli))
    pushed = _handler(f"{base} hook pushed --agent claude", asyncRewake=True, timeout=3600)
    failed = pushed if REWAKE_ON_FAILURE else _handler(f"{base} hook pushed --agent claude --record-only", timeout=10)
    return {
        "PostToolUse": [{"matcher": "Bash", "hooks": [pushed]}],
        "PostToolUseFailure": [{"matcher": "Bash", "hooks": [failed]}],
        "Stop": [{"hooks": [_handler(f"{base} hook stop --agent claude")]}],
    }


def codex_hooks(cli: Path) -> dict[str, list[dict]]:
    base = shlex.quote(str(cli))
    return {
        "PostToolUse": [{"matcher": "Bash", "hooks": [_handler(f"{base} hook pushed --agent codex")]}],
        "Stop": [{"hooks": [_handler(f"{base} hook stop --agent codex")]}],
    }


def _ours(handler: object) -> bool:
    """Ours: exactly `<absolute path>/ci-scope hook {pushed|stop} --agent {claude|codex} [--record-only]`, from any
    hooks folder, so an entry of an earlier install with another folder is found too, and a longer command is not."""
    command = handler.get("command") if isinstance(handler, dict) else None
    try:
        words = shlex.split(command) if isinstance(command, str) else []
    except ValueError:
        return False
    if words[-1:] == ["--record-only"]:
        words = words[:-1]
    return (
        len(words) == 5
        and words[0].startswith("/")
        and Path(words[0]).name == "ci-scope"
        and words[1:2] == ["hook"]
        and words[2] in {"pushed", "stop"}
        and words[3] == "--agent"
        and words[4] in {"claude", "codex"}
    )


def _without_ours(groups: list) -> tuple[list, int]:
    """The event's groups minus our handlers (a group left empty only because ours went is dropped), and how many
    kept groups come before the first dropped one (all of them when none was dropped)."""
    kept, place = [], None
    for group in groups:
        handlers = group.get("hooks") if isinstance(group, dict) else None
        if not isinstance(handlers, list):
            kept.append(group)
            continue
        rest = [h for h in handlers if not _ours(h)]
        if place is None and handlers and not rest:
            place = len(kept)
        if rest or not handlers:
            kept.append({**group, "hooks": rest} if len(rest) != len(handlers) else group)
    return kept, len(kept) if place is None else place


MANAGED = frozenset({"PostToolUse", "PostToolUseFailure", "Stop"})


def merge_hooks(document: dict, wanted: dict[str, list[dict]]) -> dict:
    """Remove every handler of ours, then put `wanted` where ours were (else last); everything else stays as it is."""
    hooks = document.get("hooks", {})
    if not isinstance(hooks, dict) or not all(isinstance(groups, list) for groups in hooks.values()):
        raise AgentHookError("its hooks are not an object of lists")
    merged, places = {}, {}
    for event, groups in hooks.items():  # only the events we manage: an entry elsewhere was put there by hand
        rest, places[event] = _without_ours(groups) if event in MANAGED else (groups, len(groups))
        if rest or not groups or event in wanted:
            merged[event] = rest
    for event, groups in wanted.items():  # back where ours were: Codex keys its trust by position
        rest = merged.get(event, [])
        at = places.get(event, len(rest))
        merged[event] = rest[:at] + groups + rest[at:]
    result = dict(document)
    if merged or ("hooks" in document and not hooks):
        result["hooks"] = merged
    else:
        result.pop("hooks", None)
    return result


def _block_span(text: str) -> tuple[int, int] | None:
    begins, ends = text.count(BEGIN), text.count(END)
    if begins == ends == 0:
        return None
    start, end = text.find(BEGIN), text.find(END)
    if begins != 1 or ends != 1 or end < start:
        raise AgentHookError("its ci-scope markers are broken; fix or remove them by hand")
    end += len(END)
    for newline in ("\r\n", "\n"):
        if text.startswith(newline, end):
            return start, end + len(newline)
    return start, end


def set_block(text: str, body: str | None) -> str:
    """Put the marked block in place (replace it, or append it), or remove it when `body` is None.

    Appending adds one newline before the block when the text ends without one, and one blank line otherwise, so
    removing the block gives back the text exactly as it was."""
    span = _block_span(text)
    block = f"{BEGIN}\n{body}{END}\n" if body is not None else ""
    if span:
        before, after = text[: span[0]], text[span[1] :]
        # an editor turned the whole file, our block included, into CRLF: keep it so, and our separator is CRLF too
        separator = "\r\n" if text.startswith(BEGIN + "\r\n", span[0]) else "\n"
        block = block.replace("\n", separator)
        if not block and not after and before.endswith(separator):
            before = before[: -len(separator)]
        return before + block + after
    if not block:
        return text
    return text + ("\n" if text else "") + block


class Plan:
    """Every file change, decided before the first write so a refusal leaves all files as they were."""

    def __init__(self) -> None:
        self.changes: list[tuple[Path, str | None, str]] = []

    def add(self, path: Path, old: str | None, new: str) -> None:
        if old == new:
            return
        try:  # fail now, not halfway through the writes (a lone surrogate escape is valid JSON)
            new.encode("utf-8")
        except UnicodeEncodeError as error:
            raise AgentHookError(f"{path}: cannot write it as UTF-8 ({error}); not changing anything") from None
        # the backup, the temp file and the rename all need the folder; the file itself too when it exists
        if not os.access(path.parent, os.W_OK) or (path.exists() and not os.access(path, os.W_OK)):
            raise AgentHookError(f"{path} is read-only; not changing anything")
        self.changes.append((path, old, new))

    def apply(self) -> list[Path]:
        for path, old, _ in self.changes:  # another program wrote it since: its change would be lost
            if _read(path) != old:
                raise AgentHookError(
                    f"{path} changed after it was checked; it was left as it is, run the installer again"
                )
        stamp = time.strftime("%Y%m%d-%H%M%S")
        for path, old, _ in self.changes:  # every backup is on disk before the first file changes
            if old is not None:
                backup(path, stamp)
        for path, _, new in self.changes:
            write_atomic(path, new)
        return [path for path, _, _ in self.changes]


def backup(path: Path, stamp: str) -> Path:
    """A copy beside the file, created with the file's own mode so a copy of a private file is never readable."""
    mode = stat.S_IMODE(path.stat().st_mode)
    for n in range(100):
        target = path.with_name(f"{path.name}.ci-scope-backup-{stamp}" + (f"-{n}" if n else ""))
        try:
            fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, mode)
        except FileExistsError:
            continue
        try:
            with os.fdopen(fd, "wb") as out:
                out.write(path.read_bytes())
                out.flush()
                os.fsync(out.fileno())
        except BaseException:
            target.unlink(missing_ok=True)
            raise
        return target
    raise AgentHookError(f"too many backups of {path} in one second")


def write_atomic(path: Path, text: str) -> None:
    mode = stat.S_IMODE(path.stat().st_mode) if path.exists() else 0o644
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, name = tempfile.mkstemp(prefix=f".{path.name}.", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as out:
            out.write(text)
            out.flush()
            os.fsync(out.fileno())
        os.chmod(name, mode)
        os.replace(name, path)
    except BaseException:
        Path(name).unlink(missing_ok=True)
        raise


def _read(path: Path) -> str | None:
    """The text exactly as stored (CRLF stays CRLF)."""
    try:
        with path.open(encoding="utf-8", newline="") as file:
            return file.read()
    except FileNotFoundError:
        return None
    except (OSError, UnicodeDecodeError) as error:
        raise AgentHookError(f"cannot read {path}: {error}") from None


def plan_json(plan: Plan, path: Path, wanted: dict) -> None:
    path = path.resolve() if path.is_symlink() else path  # change the target, keep the link
    old = _read(path)
    try:
        document = json.loads(old) if old is not None else {}
    except ValueError as error:
        raise AgentHookError(f"{path} is not valid JSON ({error}); not changing anything") from None
    if not isinstance(document, dict):
        raise AgentHookError(f"{path} is not a JSON object; not changing anything")
    try:
        merged = merge_hooks(document, wanted)
    except AgentHookError as error:
        raise AgentHookError(f"{path}: {error}; not changing anything") from None
    if merged != document:
        plan.add(path, old, json.dumps(merged, indent=2, ensure_ascii=False) + "\n")


def plan_block(plan: Plan, path: Path, body: str | None) -> None:
    path = path.resolve() if path.is_symlink() else path  # change the target, keep the link
    old = _read(path)
    if old is None and body is None:
        return
    try:
        plan.add(path, old, set_block(old or "", body))
    except AgentHookError as error:
        raise AgentHookError(f"{path}: {error}") from None


CLIENTS = (
    (".claude", "CLAUDE_CONFIG_DIR", "settings.json", "CLAUDE.md", claude_hooks),
    (".codex", "CODEX_HOME", "hooks.json", "AGENTS.md", codex_hooks),
)


def prepare(home: Path, cli: Path | None = None, *, uninstall: bool = False) -> Callable[[], list[str]]:
    """Read and check every file now; the returned function writes them. Uninstall removes our entries and block
    and keeps the files, even one the install created (an empty one is read as no hooks and no instructions)."""
    cli = (cli or cli_path(home)).absolute()
    plan, lines = Plan(), []
    for folder, variable, settings, notes, hooks in CLIENTS:
        moved = os.environ.get(variable)
        if moved and Path(moved).expanduser().resolve() != (home / folder).resolve():
            raise AgentHookError(f"{variable} is set; this installer writes only ~/{folder}; not changing anything")
        if not (home / folder).is_dir():
            lines.append(f"~/{folder} not found: skipped")
            continue
        plan_json(plan, home / folder / settings, {} if uninstall else hooks(cli))
        plan_block(plan, home / folder / notes, None if uninstall else INSTRUCTIONS)

    def apply() -> list[str]:
        changed = plan.apply()
        result = lines + ([f"updated {p}" for p in changed] or ["nothing to change"])
        return result + ([CODEX_TRUST] if any(".codex" in p.parts for p in changed) else [])

    return apply


def run(home: Path, cli: Path | None = None, *, uninstall: bool = False) -> list[str]:
    return prepare(home, cli, uninstall=uninstall)()
