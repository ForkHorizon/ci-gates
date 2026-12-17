#!/usr/bin/env python3
"""Install the CI Scope git hooks once per device through a global core.hooksPath."""

from __future__ import annotations

import argparse
import os
import shlex
import shutil
import stat
import subprocess
import sys
import tempfile
import time
from pathlib import Path

if __package__:  # imported as scripts.install_hooks
    from .hooks_installer import install_agent_hooks
else:  # run as a script (also under python -I): always the module beside this file, never one on PYTHONPATH
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    from hooks_installer import install_agent_hooks

HOOKS = ("pre-commit", "pre-push")
GATES = Path(__file__).resolve().parents[1]


class InstallError(RuntimeError):
    pass


def wrapper_python() -> str:
    """The installer's own interpreter, so the hooks work under an app's PATH; python3 when it is too old to run
    the checks (they need 3.10)."""
    return sys.executable if sys.executable and sys.version_info >= (3, 10) else "python3"


def global_hooks_path() -> str:
    result = subprocess.run(
        ["git", "config", "--global", "--get", "core.hooksPath"], capture_output=True, text=True, check=False
    )
    return result.stdout.strip()


def _written_by_ci_scope(path: Path) -> bool:
    text = path.read_bytes().decode("utf-8", errors="replace")
    # The marker is in every file we write; the other two phrases cover files from the first release.
    return "ci-scope-managed-hook" in text or "install_hooks.py" in text or "ci_scope_cli.py" in text


def install_built_cli(partial: Path, wrapper: Path) -> None:
    try:
        os.link(partial, wrapper)  # Atomically create an absent destination.
    except FileExistsError:
        if not wrapper.is_file() or not _written_by_ci_scope(wrapper):
            raise InstallError(
                f"{wrapper} already exists and was not written by CI Scope; not overwriting it"
            ) from None
        os.replace(partial, wrapper)


def install(hooks_dir: Path, gates: Path = GATES, *, set_config: bool = True) -> list[Path]:
    """Write the hooks and the CLI wrapper into `hooks_dir`; point git at it unless another path is configured."""
    current = global_hooks_path()
    if set_config and current and Path(current).expanduser().resolve() != hooks_dir.resolve():
        raise InstallError(f"core.hooksPath is already set to {current}; not overwriting it")
    hooks_dir.mkdir(parents=True, exist_ok=True)
    for name in (*HOOKS, "ci-scope-check", "ci-scope"):
        existing = hooks_dir / name
        if existing.exists() and not _written_by_ci_scope(existing):
            raise InstallError(f"{existing} already exists and was not written by CI Scope; not overwriting it")
    written: list[Path] = []
    for name in HOOKS:
        target = hooks_dir / name
        shutil.copyfile(gates / "scripts/hooks/ci-scope-hook", target)
        target.chmod(target.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)
        written.append(target)
    wrapper = hooks_dir / "ci-scope-check"
    wrapper.write_text(
        f"#!/bin/sh\npy={shlex.quote(wrapper_python())}\n"
        '[ -x "$py" ] || py=python3  # the installing interpreter is gone (upgraded, venv deleted)\n'
        f'exec "$py" {shlex.quote(str(gates / "scripts/ci_scope_cli.py"))} "$@"\n',
        encoding="utf-8",
    )
    wrapper.chmod(0o755)
    written.append(wrapper)
    if set_config:
        subprocess.run(["git", "config", "--global", "core.hooksPath", str(hooks_dir)], check=True)
    return written


def _remove_stale_partials(hooks_dir: Path, max_age: float = 3600) -> None:
    """Delete half-built binaries left by an install that was killed; a running build is far younger than an hour."""
    for partial in hooks_dir.glob(".ci-scope.*.partial"):
        try:
            info = partial.lstat()
            if stat.S_ISREG(info.st_mode) and time.time() - info.st_mtime > max_age:
                partial.unlink()
        except OSError:
            continue


def install_agent_cli(hooks_dir: Path, gates: Path = GATES, bin_dir: Path | None = None) -> list[Path]:
    """Write the `ci-scope` wrapper beside `ci-scope-check`, and link it from ~/.local/bin when that folder exists
    and the name is free or already ours. Refuses to overwrite a wrapper CI Scope did not write."""
    wrapper = (hooks_dir / "ci-scope").absolute()
    if wrapper.exists() and not _written_by_ci_scope(wrapper):
        raise InstallError(f"{wrapper} already exists and was not written by CI Scope; not overwriting it")
    hooks_dir.mkdir(parents=True, exist_ok=True)
    _remove_stale_partials(hooks_dir)
    # Build beside the final path and rename atomically so an interrupted update leaves the last working CLI.
    fd, name = tempfile.mkstemp(prefix=".ci-scope.", suffix=".partial", dir=hooks_dir)
    os.close(fd)
    partial = Path(name)
    try:
        result = subprocess.run(
            [
                "go",
                "build",
                "-trimpath",
                "-ldflags",
                "-X main.installMarker=ci-scope-managed-hook",
                "-o",
                str(partial),
                "./cmd/ci-scope",
            ],
            cwd=gates,
            capture_output=True,
            text=True,
            check=False,
        )
        if result.returncode:
            raise InstallError("could not build the Go ci-scope CLI; install Go and retry")
        partial.chmod(0o755)
        install_built_cli(partial, wrapper)
    finally:
        partial.unlink(missing_ok=True)
    written = [wrapper]
    folder = Path.home() / ".local/bin" if bin_dir is None else bin_dir
    link = folder / "ci-scope"
    if not folder.is_dir():
        return written
    if link.is_symlink() and link.resolve() == wrapper.resolve():
        return [*written, link]
    try:
        link.symlink_to(wrapper)  # refuses a name that is taken, so a foreign file or link is left alone
    except OSError as error:  # the link is a convenience: the hooks and wrappers are already in place
        print(f"install_hooks: could not link {link}: {error.strerror}", file=sys.stderr)
        return written
    return [*written, link]


def parse_args(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(prog="install_hooks.py", description=__doc__)
    parser.add_argument(
        "hooks_dir", nargs="?", type=Path, help="default: $CI_SCOPE_HOOKS_DIR or ~/.config/ci-scope/hooks"
    )
    parser.add_argument("--agents", action="store_true", help="also add the ci-scope hooks to Claude Code and Codex")
    parser.add_argument("--uninstall", action="store_true", help="with --agents: remove what --agents added")
    args = parser.parse_args(argv)
    if args.uninstall and not args.agents:
        parser.error("--uninstall works only with --agents")
    if args.hooks_dir is None:
        args.hooks_dir = Path(os.environ.get("CI_SCOPE_HOOKS_DIR", Path.home() / ".config/ci-scope/hooks"))
    return args


def main(argv: list[str]) -> int:
    try:
        args = parse_args(argv)
    except SystemExit as stop:
        return int(stop.code or 0)
    hooks_dir = args.hooks_dir
    try:  # the agent files are read and checked first: a refusal there (bad JSON, read-only, markers) leaves the git hooks untouched too
        apply = list
        if args.agents:
            apply = install_agent_hooks.prepare(Path.home(), hooks_dir / "ci-scope", uninstall=args.uninstall)
        written = [] if args.uninstall else install(hooks_dir) + install_agent_cli(hooks_dir)
        lines = apply()
    except (InstallError, install_agent_hooks.AgentHookError, OSError) as error:
        print(f"install_hooks: {error}", file=sys.stderr)
        return 2
    if written:
        print(f"Installed {len(written)} files in {hooks_dir}")
    for line in lines:
        print(line)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
