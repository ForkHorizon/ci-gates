"""Trusted command adapters for the unified CI Scope executor."""

from __future__ import annotations

import json
import os
import sys
from pathlib import Path

try:
    from ci_agent.ci_scope_go_cli import go_command
    from ci_policy.ci_scope_manifest import ManifestError
    from ci_policy.ci_scope_models import CheckSpec
    from workflow_progress.git_paths import disk_spelling, repo_files
except ModuleNotFoundError:  # Imported as scripts.ci_scope_adapters by tools.
    from ..ci_agent.ci_scope_go_cli import go_command
    from ..ci_policy.ci_scope_manifest import ManifestError
    from ..ci_policy.ci_scope_models import CheckSpec
    from ..workflow_progress.git_paths import disk_spelling, repo_files


DEFAULT_AI_MODEL = "qwen3-coder:30b-a3b-q4_K_M"


def _code_linter(check: CheckSpec, root: Path, gates: Path, revisions: tuple[str, str], event: str) -> list[list[str]]:
    base, head = revisions
    mode = str(check.params.get("mode", "auto"))
    if mode == "auto":
        # A local run (git hook) checks what is being committed, so old code that predates the project cannot block it.
        mode = "changed" if event in {"pull_request", "merge_group"} else "worktree" if event == "local" else "all"
    command = [
        sys.executable,
        str(gates / "scripts/code-linter.py"),
        "--root",
        str(root),
        "--mode",
        mode,
    ]
    if mode == "changed":
        command += ["--base", base, "--head", head]
    if check.config:
        command += ["--config", check.config]
        if Path(check.config).is_absolute():
            command.append("--trusted-config")
    if check.params.get("coverage_mode"):
        command += ["--coverage-mode", str(check.params["coverage_mode"])]
    guard = [
        sys.executable,
        str(gates / "scripts/policy_signature_guard.py"),
        "--root",
        str(root),
        "--base",
        base,
        "--head",
        head,
        "--allowed-signers",
        str(gates / "configs/allowed_signers"),
    ]
    # Server-held configs turn the guard off: the protected-files baseline plus the owner's passkey replace signed commits.
    guarded = mode == "changed" and check.params.get("signature_guard", True)
    return [guard, command] if guarded else [command]


SKIP_FLAG = "--ci-scope-skipped"


def _skipped(message: str) -> list[list[str]]:
    """A check with nothing to run: prints why and exits 0 for the manifest worker; `skip_reason` reports it as
    skipped (not passed) to the server, which fails a required check that did not run."""
    return [[sys.executable, "-c", f"print({message!r})", SKIP_FLAG, message]]


def skip_reason(commands: list[list[str]]) -> str | None:
    command = commands[0] if len(commands) == 1 else []
    return command[-1] if len(command) > 1 and command[-2] == SKIP_FLAG else None


def _python_quality(check: CheckSpec, root: Path, gates: Path) -> list[list[str]]:
    workdir = root / check.workdir
    has_config = (workdir / "ruff.toml").is_file() or (workdir / ".ruff.toml").is_file()
    pyproject = workdir / "pyproject.toml"
    has_config = has_config or (pyproject.is_file() and "[tool.ruff" in pyproject.read_text(encoding="utf-8"))
    config = [] if has_config else ["--config", str(gates / "configs/ruff-strict.toml")]
    return [
        ["ruff", "check", *config, "."],
        ["ruff", "format", "--check", *config, "."],
    ]


def _python_pytest(check: CheckSpec, root: Path) -> list[list[str]]:
    # pytest exits non-zero ("file or directory not found: tests") when the project has no tests/
    # directory, which would make a toolkit manifest block every edit in repositories whose tests
    # live elsewhere. Skip with a visible message instead.
    if not (root / check.workdir / "tests").is_dir():
        return _skipped("python-pytest skipped: no tests directory in the project")
    return [["python3", "-m", "pytest", "tests", "-q"]]


# Check types that run one of the gates' own scripts: it prints one finding per line (failure_digest reads them).
GATE_SCRIPTS = {
    "forbidden-constructs": "forbidden_constructs.py",
    "duplicate-blocks": "duplicate_blocks.py",
    "file-roles": "file_roles.py",
    "agent-docs-stable": "agent_docs_stable.py",
    "test-protection": "",  # `ci-scope gate test-protection`, in Go
}


def _shape_checks(check: CheckSpec, root: Path, gates: Path, revisions: tuple[str, str], event: str) -> list[list[str]]:
    script, mode = GATE_SCRIPTS[check.type], str(check.params.get("mode", "new"))
    command = [sys.executable, str(gates / f"scripts/{script}")] if script else go_command(gates, "gate", check.type)
    command += ["--root", str(root), "--mode", mode, "--git-mode", "worktree" if event == "local" else "committed"]
    command += ["--base", revisions[0], "--head", revisions[1]]
    if check.type == "duplicate-blocks":
        command += ["--min-lines", str(check.params.get("min_lines", 10))]
    if check.config:
        command += ["--config", str(root / check.config)]
    if check.params.get("files") and check.type != "test-protection":  # it asks git for the changed files only
        command += ["--files", str(check.params["files"])]
    return [command]


_GOFMT = "import subprocess,sys; files=subprocess.check_output(['gofmt','-l','.'], text=True); print(files, end=''); sys.exit(bool(files))"
_GO_SKIP_DIRS = {"vendor", "node_modules", "DerivedData", "build", "dist", "target"}


def _go_modules(root: Path, workdir: Path, names: list[str]) -> list[Path]:
    """Directories holding a listed go.mod, relative to workdir; hidden and dependency directories are skipped."""
    names = map(disk_spelling(root), names if workdir.is_dir() else [])
    # lower() and samefile(): the Mac's disk ignores letter case, and a workdir can be a symlink
    mods = [root / name for name in names if Path(name).name.lower() == "go.mod" and (root / name).is_file()]
    modules = [mod.parent.relative_to(top) for mod in mods for top in mod.parents if top.samefile(workdir)]
    return [m for m in modules if not any(part.startswith(".") or part in _GO_SKIP_DIRS for part in m.parts)]


def _go_quality(check: CheckSpec, root: Path) -> list[list[str]]:
    # `./...` stops at nested modules, so a repository with go.mod only below the root (agent/, agent/watchdog/)
    # needs every module checked in its own directory; run from the root it fails with "no modules specified".
    modules = _go_modules(root, root / check.workdir, repo_files(root, check.params.get("files")))
    if not modules:
        return _skipped("go-quality skipped: no go.mod in the project")
    commands: list[list[str]] = []
    for module in modules:

        def inside(*command: str, module: Path = module) -> list[str]:
            return ["sh", "-c", 'cd "$0" && exec "$@"', str(module), *command]

        commands += [
            inside("go", "mod", "download"),
            inside("go", "vet", "./..."),
            inside(sys.executable, "-c", _GOFMT),
            inside("golangci-lint", "run", "./..."),
        ]
    return commands


def _server_defined(check: CheckSpec, root: Path, revisions: tuple[str, str]) -> list[list[str]]:
    if check.type == "project-tests":
        os.environ.update(CI_SCOPE_BASE_SHA=revisions[0], CI_SCOPE_HEAD_SHA=revisions[1])  # env: command text is a key
        return [["/bin/sh", "-c", str(step["command"])] for step in check.params.get("steps") or [check.params]]
    return _rust_quality(root, check.workdir)


def _rust_quality(root: Path, workdir: str) -> list[list[str]]:
    commands = [
        ["cargo", "fmt", "--all", "--", "--check"],
        ["cargo", "clippy", "--workspace", "--all-targets", "--", "-D", "warnings"],
    ]
    if (root / workdir / "deny.toml").is_file():
        commands.append(["cargo", "deny", "check"])
    return commands


# The agent checks every job out clean (git clean -x removes node_modules), so the compiler must be installed first.
# Frozen lockfile, no lifecycle scripts: the install reads the pull request's package.json but never runs its scripts.
_WEB_INSTALL = (
    ("pnpm-lock.yaml", ("pnpm", "install", "--frozen-lockfile", "--ignore-scripts")),
    ("package-lock.json", ("npm", "ci", "--ignore-scripts")),
    ("yarn.lock", ("yarn", "install", "--frozen-lockfile", "--ignore-scripts")),
)


def _web_install(workdir: Path) -> list[str] | None:
    return next((list(command) for lock, command in _WEB_INSTALL if (workdir / lock).is_file()), None)


def _declared_packages(workdir: Path) -> set[str]:
    try:
        manifest = json.loads((workdir / "package.json").read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return set()
    names: set[str] = set()
    for section in ("dependencies", "devDependencies"):
        found = manifest.get(section) if isinstance(manifest, dict) else None
        names.update(found if isinstance(found, dict) else ())
    return names


def _web_quality(check: CheckSpec, root: Path) -> list[list[str]]:
    workdir = root / check.workdir
    compiler = workdir / "node_modules/typescript/bin/tsc"
    install = None if compiler.is_file() else _web_install(workdir)
    commands = [install] if install else []
    commands.append(["node", str(compiler), "--noEmit"])
    binaries = workdir / "node_modules/.bin"
    declared = _declared_packages(workdir) if install else set()
    for tool, arguments in (("eslint", ["."]), ("knip", []), ("jscpd", ["."])):
        if (binaries / tool).is_file() or tool in declared:
            commands.append([str(binaries / tool), *arguments])
    return commands


def _web_test() -> list[list[str]]:
    return [["node", "scripts/test.mjs"]]


def _swift_quality(
    check: CheckSpec, root: Path, gates: Path, revisions: tuple[str, str], event: str
) -> list[list[str]]:
    base, head = revisions
    prefix = [
        sys.executable,
        str(gates / "scripts/swift-quality-gate.py"),
        "--root",
        str(root),
    ]
    if check.config:
        prefix += ["--config", check.config]
    mode = "worktree" if event == "local" else ("changed" if event in {"pull_request", "merge_group"} else "all")
    commands = []
    if check.params.get("run_build", True):
        commands.append([*prefix, "--stage", "build", "--mode", "all"])
    commands.append([*prefix, "--stage", "format", "--mode", mode, "--base", base, "--head", head])
    commands.append([*prefix, "--stage", "dead-code", "--mode", "all"])
    return commands


def _configured(script: str, check: CheckSpec, root: Path, gates: Path) -> list[list[str]]:
    command = [sys.executable, str(gates / f"scripts/{script}"), "--root", str(root)]
    if check.config:
        command += ["--config", check.config]
    return [command]


def _slop_review(check: CheckSpec, gates: Path, revisions: tuple[str, str]) -> list[list[str]]:
    base, head = revisions
    command = [
        sys.executable,
        str(gates / "scripts/slop-review.py"),
        "--base",
        base,
        "--head",
        head,
    ]
    if check.config:
        command += ["--config", check.config]
    command += ["--model", str(check.params.get("model", DEFAULT_AI_MODEL))]
    return [command]


def commands_for(
    check: CheckSpec,
    root: Path,
    gates: Path,
    revisions: tuple[str, str],
    event: str = "pull_request",
) -> list[list[str]]:
    if check.type in {"rust-quality", "project-tests"}:
        return _server_defined(check, root, revisions)
    if check.type == "code-linter":
        commands = _code_linter(check, root, gates, revisions, event)
    elif check.type == "python-quality":
        commands = _python_quality(check, root, gates)
    elif check.type == "python-pytest":
        commands = _python_pytest(check, root)
    elif check.type in GATE_SCRIPTS:
        commands = _shape_checks(check, root, gates, revisions, event)
    elif check.type == "web-quality":
        commands = _web_quality(check, root)
    elif check.type == "web-test":
        commands = _web_test()
    elif check.type == "go-quality":
        commands = _go_quality(check, root)
    elif check.type == "swift-quality":
        commands = _swift_quality(check, root, gates, revisions, event)
    elif check.type == "swift-compile":
        commands = _configured("swift-compile-gate.py", check, root, gates)
    elif check.type == "slop-review":
        commands = _slop_review(check, gates, revisions)
    else:
        raise ManifestError(f"unsupported executor adapter: {check.type}")
    return commands
