"""Run a project's server-held checks on a working tree or a pull request checkout."""

from __future__ import annotations

import json
import os
import signal
import subprocess
import tempfile
from collections.abc import Callable
from dataclasses import dataclass, replace
from pathlib import Path

try:
    from step_tracking.ci_scope_activity import CURRENT, MarkerTail, command_step, emit, without_redraws
    from step_tracking.command_output import check_env
    from ci_runner.ci_scope_adapters import GATE_SCRIPTS, commands_for, skip_reason
    from ci_agent.ci_scope_agent_target import git, repository_slug
    from step_tracking.cargo_test_total import listed_total
    from step_tracking.remembered_total import remember_total, remembered_total
    from step_tracking.check_commands import started
    from ci_agent.ci_scope_errors import CliError
    from ci_agent.ci_scope_server import Server, fetch_approved_tests, fetch_project_with_approvals, open_test_request
    from step_tracking.ci_scope_results import COUNT_UNKNOWN, MAX_RAW_DETAIL, check_result, clip, verdict_line
    from step_tracking.legacy_gates import legacy_gate_workflows
    from ci_policy.protected_files import check_protected_files, select_protected_paths
    from ci_runner.server_config import build_check_specs
    from step_tracking.step_counter import StepCounter
    from step_tracking.step_plan import ACTIVE, StepPlan, check_steps
    from workflow_progress.failure_digest import OWNER_RULES, digest
    from workflow_progress.git_paths import list_git_files, split_git_paths
except ModuleNotFoundError:
    from .step_tracking.ci_scope_activity import CURRENT, MarkerTail, command_step, emit, without_redraws
    from .step_tracking.command_output import check_env
    from .ci_runner.ci_scope_adapters import GATE_SCRIPTS, commands_for, skip_reason
    from .ci_agent.ci_scope_agent_target import git, repository_slug
    from .step_tracking.cargo_test_total import listed_total
    from .step_tracking.remembered_total import remember_total, remembered_total
    from .step_tracking.check_commands import started
    from .ci_agent.ci_scope_errors import CliError
    from .ci_agent.ci_scope_server import Server, fetch_approved_tests, fetch_project_with_approvals, open_test_request
    from .step_tracking.ci_scope_results import COUNT_UNKNOWN, MAX_RAW_DETAIL, check_result, clip, verdict_line
    from .step_tracking.legacy_gates import legacy_gate_workflows
    from .ci_policy.protected_files import check_protected_files, select_protected_paths
    from .ci_runner.server_config import build_check_specs
    from .step_tracking.step_counter import StepCounter
    from .step_tracking.step_plan import ACTIVE, StepPlan, check_steps
    from .workflow_progress.failure_digest import OWNER_RULES, digest
    from .workflow_progress.git_paths import list_git_files, split_git_paths

__all__ = [  # the result helpers live in ci_scope_results and are re-exported here for existing callers
    "MAX_RAW_DETAIL",
    "TESTS_RUN",
    "RunRequest",
    "check_result",
    "clip",
    "run_checks",
    "run_checks_versioned",
    "run_command",
    "verdict_line",
]
TIERS = {"edit": {"fast"}, "commit": {"fast"}, "push": {"fast", "full"}}
MAX_OUTPUT = 16_000  # enough of a check's output for failure_digest to see every reported location
REASON_ENV = "CI_SCOPE_TEST_EDIT_REASON"
Runner = Callable[[list[str], Path], tuple[int, str]]
# Set by run_command: tests counted in its last run (`done`, of which `skipped` when there were any) and the total
# they were counted against (listed or remembered).
TESTS_RUN: dict[str, int] = {}
TEST_CHECKS = {"project-tests", "python-pytest", "web-test"}  # checks whose whole job is to run tests


@dataclass(frozen=True)
class RunRequest:
    root: Path
    gates: Path
    tier: str = "push"
    event: str = "local"  # "local" = working tree, "pull_request" = clean checkout of `revisions`
    revisions: tuple[str, str] | None = None  # (base, head) commits
    repository: str | None = None  # owner/name, defaults to the origin remote
    config_version: int | None = None  # rerun with a past version of the server config


def _listed_files(root: Path) -> bytes:
    """The run's one git file list. No list, no run: every gate would pass on an empty one."""
    try:
        return list_git_files(root)
    except RuntimeError as error:
        raise CliError(str(error)) from error


def observed_files(
    root: Path, patterns: list[str], baseline: dict[str, str], listed: bytes | None = None
) -> dict[str, str | None]:
    names = split_git_paths(list_git_files(root) if listed is None else listed)
    paths = set(select_protected_paths(names, patterns)) | set(baseline)
    result: dict[str, str | None] = {}
    for path in sorted(paths):
        file = root / path
        result[path] = (
            file.read_text(encoding="utf-8", errors="replace") if file.is_file() and not file.is_symlink() else None
        )
    return result


MAX_CAPTURE_BYTES = 64 * 1024 * 1024
TIMEOUT_SECONDS = 1_800
WATCH_SECONDS = 0.05


def _wait_within_limits(process: subprocess.Popen, sink: tempfile._TemporaryFileWrapper) -> None:
    """Kills the command when its output file outgrows the capture limit or it runs too long.

    Watched from here, not with RLIMIT_FSIZE: that limit is inherited by everything the command spawns and
    killed `swift build` (SIGXFSZ) as soon as it wrote any build artifact larger than the output limit.
    """
    waited = 0.0
    while True:
        try:
            process.wait(WATCH_SECONDS)
            return
        except subprocess.TimeoutExpired:
            waited += WATCH_SECONDS
            if os.fstat(sink.fileno()).st_size > MAX_CAPTURE_BYTES or waited > TIMEOUT_SECONDS:
                os.killpg(process.pid, signal.SIGKILL)
                process.wait()
                if waited > TIMEOUT_SECONDS:
                    raise subprocess.TimeoutExpired(process.args, TIMEOUT_SECONDS) from None
                return


def run_command(command: list[str], cwd: Path) -> tuple[int, str]:
    # Output goes to a size-watched temporary file, so a noisy or hostile command cannot fill this process's memory.
    env, plan = check_env(command), ACTIVE["plan"]
    total = plan.exact_total() if plan else listed_total(command, cwd, env) or remembered_total(command, cwd)
    counter = StepCounter(plan, cwd) if plan else None  # a check's step: counted towards the check's total
    with tempfile.TemporaryFile() as sink, MarkerTail(sink.fileno(), total, counter) as tail:
        try:
            with started(command, cwd=cwd, stdout=sink, stderr=subprocess.STDOUT, env=env) as process:
                _wait_within_limits(process, sink)
        except (OSError, subprocess.TimeoutExpired) as error:
            return 127, str(error)
        sink.seek(max(0, sink.seek(0, 2) - MAX_OUTPUT * 16))  # generous: cargo's bar redraws are dropped later
        output = without_redraws(sink.read().decode("utf-8", errors="replace"))[-MAX_OUTPUT:]
    counter = tail.counter  # after the tail's last read: every test counted
    TESTS_RUN.update(done=counter.done, total=total or 0, **({"skipped": counter.skipped} if counter.skipped else {}))
    if not plan and process.returncode == 0 and counter.done:  # a step is remembered by StepPlan.end
        remember_total(command, cwd, counter.done)
    return process.returncode, output


def _test_edit_files(
    server: Server, repository: str, directory: Path, protected: dict[str, set[str | None]]
) -> tuple[Path, Path, Path]:
    """The owner's approved test edits and approved protected files for the test-protection check to read, and
    where it writes what is left."""
    approved, wanted, config = (
        directory / "test-approved.json",
        directory / "test-request.json",
        directory / "config-approved.json",
    )
    approved.write_text(json.dumps(fetch_approved_tests(server, repository)), encoding="utf-8")
    entries = [{"path": path, "fingerprint": fp} for path, prints in protected.items() for fp in prints if fp]
    config.write_text(json.dumps(entries), encoding="utf-8")
    return approved, wanted, config


def _with_test_files(commands: list[list[str]], test_files: tuple[Path, Path, Path]) -> list[list[str]]:
    """The test-protection command reads the approved edits and writes the ones still waiting for the owner."""
    return [
        [
            *command,
            "--approved",
            str(test_files[0]),
            "--request-out",
            str(test_files[1]),
            "--config-approved",
            str(test_files[2]),
        ]
        for command in commands
    ]


def _ask_owner(server: Server, repository: str, request_file: Path, result: dict) -> None:
    """A failed test-protection on the working tree opens a request for the owner and says what to do next."""
    items = json.loads(request_file.read_text(encoding="utf-8")) if request_file.is_file() else []
    reason = os.environ.get(REASON_ENV, "").strip()
    if not items:
        return
    if not reason:
        note = f"to ask the owner set {REASON_ENV}='why the tests change'"
    else:
        try:
            number = open_test_request(server, repository, items, reason)
            note = f"request #{number}: owner approves in the Inbox, then commit again"
        except CliError as error:
            note = f"could not ask the owner: {error}"
    result["detail"] = f"{result['detail'].rstrip()} | {note}"


def _only_runner_config(output: str) -> bool:
    found = digest(output, "test-protection")
    return found.structured and not found.unread and all(item.rule in OWNER_RULES for item in found.findings)


def _run_spec(spec, commands: list[list[str]], root: Path, runner: Runner, plan: StepPlan | None = None) -> dict:
    """One check's result: skipped with the adapter's reason, or passed with its test count, or failed."""
    reason = skip_reason(commands)
    if reason:
        return {"id": spec.id, "status": "skipped", "detail": reason}
    if plan:
        plan.prepare(commands, check_env)
    try:
        return _run_commands(spec, commands, root, runner, plan)
    finally:
        ACTIVE["plan"] = None


def _run_commands(spec, commands: list[list[str]], root: Path, runner: Runner, plan: StepPlan | None) -> dict:
    outcome, detail, done, expected, skipped = 0, "", 0, 0, 0
    for index, command in enumerate(commands, start=1):
        command_step(spec.id, index, len(commands), command)  # also marks the check running
        if plan:
            plan.begin(index - 1, root)
        TESTS_RUN.clear()
        code, output = runner(command, root)
        if plan:
            plan.end(code, TESTS_RUN.get("done", 0), TESTS_RUN.get("skipped", 0))
        done += TESTS_RUN.get("done", 0)
        expected += max(TESTS_RUN.get("done", 0), TESTS_RUN.get("total", 0)) if TESTS_RUN.get("done") else 0
        skipped += TESTS_RUN.get("skipped", 0)
        if code != 0:
            outcome, detail = code, output
            break
    gate = spec.type if outcome == 1 and spec.type in GATE_SCRIPTS else ""  # 2 is an error of the script itself
    result = check_result(spec.id, outcome, detail, (done, expected, skipped), gate)
    if not outcome and not done and spec.type in TEST_CHECKS:
        result["detail"] = COUNT_UNKNOWN  # a pass that cannot show its tests must not look like one that can
    if gate == "test-protection" and _only_runner_config(detail):
        result["deferred"] = True  # the PR gate blocks it; a local hook must not stop the commit before
    return result


def run_checks(request: RunRequest, server: Server, runner: Runner = run_command) -> list[dict]:
    return run_checks_versioned(request, server, runner)[0]


def run_checks_versioned(request: RunRequest, server: Server, runner: Runner = run_command) -> tuple[list[dict], int]:
    """The results and the version of the server config they were produced with."""
    root = request.root
    repository = request.repository or repository_slug(root)
    config, baseline, approved = fetch_project_with_approvals(server, repository, request.config_version)
    patterns = config["protectedFiles"]
    listed = _listed_files(root)
    violations = check_protected_files(baseline, observed_files(root, patterns, baseline, listed), patterns, approved)
    results: list[dict] = [
        {
            "id": "protected-files",
            "status": "failed" if violations else "passed",
            "detail": ", ".join(f"{item.kind} {item.path}" for item in violations),
        }
    ]
    legacy = legacy_gate_workflows(root)
    if legacy:  # only reported when found, so clean projects see no extra item
        detail = "remove " + ", ".join(legacy) + " (GitHub Actions is not used: CI Scope is the only check)"
        results.append({"id": "legacy-gates", "status": "failed", "detail": detail})
    base, head = request.revisions or (git(root, "merge-base", "HEAD", "origin/main") or "HEAD", "HEAD")
    with tempfile.TemporaryDirectory(prefix="ci-scope-config-") as directory:
        test_files = _test_edit_files(server, repository, Path(directory), approved)
        listing = Path(directory) / "git-files"
        listing.write_bytes(listed)
        files = str(listing) if listed else ""  # a repository without files: the gates ask git themselves
        specs = [
            replace(spec, params={**spec.params, "files": files})
            for spec in build_check_specs(config, Path(directory))
            if spec.speed in TIERS[request.tier]
        ]
        emit({"plan": [*(item["id"] for item in results), *(spec.id for spec in specs)]})
        for item in results:
            emit({"check": item["id"], "state": item["status"]})
        for spec in specs:
            CURRENT["check"] = spec.id
            commands = commands_for(spec, root, request.gates, (base, head), request.event)
            if spec.type == "test-protection":
                commands = _with_test_files(commands, test_files)
            plan = StepPlan(repository, *check_steps(spec, commands))
            results.append(_run_spec(spec, commands, root, runner, plan))
            if results[-1]["status"] == "failed" and spec.type == "test-protection" and request.event == "local":
                _ask_owner(server, repository, test_files[1], results[-1])
            emit({"check": spec.id, "state": results[-1]["status"]})
    return results, int(config["version"])
