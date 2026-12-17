"""Which repository and commit a `ci-scope` command is about, and the flags its `next:` lines must repeat."""

from __future__ import annotations

import argparse
import hashlib
import re
import shlex
import subprocess
import time
from dataclasses import dataclass
from pathlib import Path

try:
    from ci_agent.ci_scope_errors import CliError, NotRegisteredError
except ModuleNotFoundError:
    from .ci_scope_errors import CliError, NotRegisteredError

HEAD = re.compile(r"[0-9a-f]{40}")
REPOSITORY = re.compile(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+")


def git(root: Path, *args: str) -> str:
    result = subprocess.run(["git", *args], cwd=root, capture_output=True, text=True, check=False)
    return result.stdout.strip() if result.returncode == 0 else ""


def repository_slug(root: Path) -> str:
    match = re.search(r"[:/]([^/:]+)/([^/]+?)(?:\.git)?$", git(root, "remote", "get-url", "origin"))
    if not match:
        raise NotRegisteredError("cannot tell the GitHub repository from the origin remote")
    return f"{match.group(1)}/{match.group(2)}"


MARKER_DAYS = 7


@dataclass(frozen=True)
class Target:
    root: Path | None  # the local checkout; None when only --repository and --head were given
    repository: str
    head: str
    flags: tuple[str, ...] = ()  # --root/--repository/--head as given, repeated in every `next:` command

    def command(self, *words: str) -> str:
        return shlex.join(["ci-scope", *words, *self.flags])


def resolve_target(args: argparse.Namespace) -> Target:
    given = Path(args.root or ".").expanduser().resolve()
    top = git(given, "rev-parse", "--show-toplevel") if given.is_dir() else ""
    root = Path(top) if top else None
    if root is not None and args.repository and not _same_repository(root, args.repository):
        if not args.head:  # its HEAD is a commit of another repository
            where = "--root" if args.root is not None else "the current directory"
            raise CliError(
                f"{where} is not a checkout of {args.repository[:80]}: "
                "pass --root <its checkout> or --head <full commit sha>"
            )
        if args.root is None:
            root = None  # the current directory is another repository: never send the agent to check it
    if root is None and not (args.repository and args.head):
        raise CliError("not a git repository: pass --root <repository>")
    repository = args.repository or repository_slug(root)
    head = args.head or git(root, "rev-parse", "HEAD")
    if not head:
        raise CliError("the checkout has no commit yet: commit, or pass --head <full commit sha>")
    if not REPOSITORY.fullmatch(repository):
        raise CliError(f"--repository must look like owner/name, not {repository[:80]!r}")
    if not HEAD.fullmatch(head):
        raise CliError("--head must be a full commit sha (40 lowercase hex characters)")
    flags: list[str] = []
    if args.root is not None:
        flags += ["--root", str(root or given)]
    if args.repository:
        flags += ["--repository", repository]
    if args.head:
        flags += ["--head", head]
    return Target(root, repository, head, tuple(flags))


def _same_repository(root: Path, repository: str) -> bool:
    try:
        return repository_slug(root).lower() == repository.lower()
    except CliError:
        return False


def is_pushed(target: Target) -> bool | None:
    """False when no remote branch contains the head; None when it cannot be told (no checkout, unknown commit).
    A branch without an upstream can still be pushed, so this asks the remote branches, not the upstream."""
    if target.root is None:
        return None
    result = subprocess.run(
        ["git", "-C", str(target.root), "branch", "-r", "--contains", target.head],
        capture_output=True,
        text=True,
        check=False,
    )
    if result.returncode != 0:
        return None
    return bool(result.stdout.strip())


def marker_name(job_id: str, updated_at: int, review_key: str | int, state: str) -> str:
    """The contract's shown-verdict marker; the state is in the name so NEEDS-OWNER does not cover a later FAILED."""
    return f"{hashlib.sha256(job_id.encode('utf-8')).hexdigest()}-{updated_at}-{review_key or 0}-{state}"


def write_marker(home: Path, name: str, now: float | None = None) -> Path:
    """Touch the marker and drop markers older than seven days."""
    folder = home / ".cache/ci-scope/shown"
    folder.mkdir(parents=True, exist_ok=True)
    limit = (time.time() if now is None else now) - MARKER_DAYS * 86_400
    for old in folder.iterdir():
        try:
            if old.is_file() and old.stat().st_mtime < limit:
                old.unlink()
        except OSError:
            continue
    path = folder / name
    path.touch()
    return path
