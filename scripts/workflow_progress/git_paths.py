from __future__ import annotations

import os
import subprocess
import sys
from collections.abc import Iterable, Set
from pathlib import Path


def split_git_paths(output: bytes | str) -> list[str]:
    if isinstance(output, bytes):
        return [os.fsdecode(value) for value in output.split(b"\0") if value]
    return [value for value in output.split("\0") if value]


def list_git_files(root: Path) -> bytes:
    """Every file git tracks or would add, NUL-separated, as git prints it. A failure is an error, never an empty list:
    with an empty list every gate would pass."""
    command = ["git", "ls-files", "-co", "--exclude-standard", "-z"]
    result = subprocess.run(command, cwd=root, capture_output=True, check=False)
    if result.returncode:
        detail = git_output_text(result.stderr).strip() or f"git ls-files exited with {result.returncode}"
        raise RuntimeError(f"cannot list the files of the repository: {detail}")
    return result.stdout


def repo_files(root: Path, listing: Path | str | None = None) -> list[str]:
    """The paths a gate may look at, sorted: from the runner's `listing` file, else from git itself."""
    output = Path(listing).read_bytes() if listing else list_git_files(root)
    if listing and not output.endswith(b"\0"):
        raise RuntimeError(f"the file list {listing} is empty or cut short")
    return sorted(set(split_git_paths(output)))  # set: git lists a file in a merge conflict once per side


def is_regular_file(root: Path, name: str) -> bool:
    """False for a listed path that is deleted, a folder, a symlink or behind a symlinked folder. `root` is resolved."""
    path = root / name
    return path.is_file() and os.path.realpath(path) == str(path)


def source_files(root: Path, names: Iterable[str], suffixes: Set[str], excluded: Set[str]) -> list[str]:
    """The listed regular files with one of the suffixes that are not below a folder with an excluded name."""
    return [
        name
        for name in names
        if (path := Path(name)).suffix.lower() in suffixes
        and excluded.isdisjoint(path.parts[:-1])
        and is_regular_file(root, name)
    ]


def git_output_text(output: bytes | str) -> str:
    if isinstance(output, bytes):
        return output.decode(sys.getfilesystemencoding(), errors="backslashreplace")
    return output
