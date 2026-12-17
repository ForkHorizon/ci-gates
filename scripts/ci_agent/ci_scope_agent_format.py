"""Print a `ci-scope` verdict: the first line, one line per check, the `next:` line, or one JSON object."""

from __future__ import annotations

import json
import os
import shlex
from pathlib import Path

try:
    from ci_agent.ci_scope_agent_state import Verdict, age, counts, running_check, since_progress_ms
    from ci_agent.ci_scope_agent_target import HEAD, Target
except ModuleNotFoundError:
    from .ci_scope_agent_state import Verdict, age, counts, running_check, since_progress_ms
    from .ci_scope_agent_target import HEAD, Target

DETAIL_LIMIT = 240
RERUN_STALL_MS = 300_000
WAIT = "(Bash timeout 600000 ms)"
NO_TARGET_NEXT = "fix the error above, then run the same ci-scope command again"


def one_line(text: object, limit: int = DETAIL_LIMIT) -> str:
    flat = " ".join(str(text or "").split())
    return flat if len(flat) <= limit else flat[: limit - 1] + "…"


def check_lines(job: dict | None, now: int) -> list[str]:
    """Live progress while the job runs, the report's checks once it has one."""
    if not job:
        return []
    report = job.get("report") or {}
    if report.get("checks") and job.get("status") not in ("leased", "running"):
        return [
            f"  {one_line(c.get('id'), 80)}  {one_line(c.get('status'), 20)}  {one_line(c.get('detail'))}".rstrip()
            for c in report["checks"]
        ]
    since = since_progress_ms(job, now)
    lines = []
    for item in job.get("progress") or []:
        parts = [
            one_line(item.get("id"), 80),
            one_line(item.get("state"), 20),
            one_line(item.get("step"), 80),
            counts(item),
        ]
        if item.get("state") == "running" and since is not None:
            parts.append(f"last progress {age(since)} ago")
        if item.get("detail"):
            parts.append(one_line(item.get("detail")))
        lines.append("  " + "  ".join(part for part in parts if part))
    return lines


def check_command(home: Path, target: Target, job: dict | None = None) -> str:
    """The installed local runner, which prints the full output that the server clips to 240 characters.
    It checks the working tree unless given the commits, so an explicit --head becomes a pull-request run."""
    hooks = Path(os.environ.get("CI_SCOPE_HOOKS_DIR") or home / ".config/ci-scope/hooks")
    root = str(target.root) if target.root else f"<your checkout of {target.repository}>"
    flags = [flag for i, flag in enumerate(target.flags) if not _root_flag(target.flags, i)]
    if "--head" in flags:
        base = str((job or {}).get("id", "")).split("~")
        if len(base) == 4 and HEAD.fullmatch(base[2]):
            flags = ["--event", "pull_request", "--base", base[2], *flags]
    return shlex.join([str(hooks / "ci-scope-check"), "--root", root, *flags, "--json"])


def _root_flag(flags: tuple[str, ...], index: int) -> bool:
    return flags[index] == "--root" or (index > 0 and flags[index - 1] == "--root")


def next_line(verdict: Verdict, target: Target, now: int, home: Path) -> str:
    """Exactly one instruction for the agent, following the contract's rerun rules."""
    wait = f"run {target.command('wait')} {WAIT}"
    rerun = f"run {target.command('rerun')}"
    if verdict.state == "FAILED":
        return _failed_next(verdict, target, home)
    if verdict.state == "RUNNING":
        return _running_next(verdict, rerun, wait, now)
    if verdict.state == "NEEDS-OWNER" and verdict.request_id is not None:
        return (
            f"tell the owner to approve request #{one_line(verdict.request_id, 20)} in the Inbox; after the approval the check "
            f"reruns by itself, then {wait}"
        )
    simple = {
        "PASSED": "nothing to do: the check passed for this commit",
        "ENVIRONMENT-ERROR": rerun,
        "CANCELLED": rerun,
        "NEEDS-OWNER": f"the owner request is being recorded; run {target.command('status')} again",
        "AGENT-OFFLINE": f"tell the owner the CI Scope agent on the Mac is not running, then {wait}",
        "NOT-TRACKED": (
            f"push the commit to a pull request that is not a draft, then {wait}"
            if verdict.reason == "not-pushed"
            else f"open a pull request that is not a draft (or ask the owner to connect {target.repository}), "
            f"then {wait}"
        ),
        "REVIEW": f"answer the findings above, then run {target.command('review', '--local')} {WAIT}",
        "INCOMPLETE": f"do what the detail above asks, then {wait}",
        "ERROR": (
            f"the CI Scope server did not answer; wait a minute, then run {target.command('status')}"
            if verdict.reason == "server"
            else f"fix the error above, then run {target.command('status')}"
        ),
        "REJECTED": "the owner rejected the request: do not ask again unless the owner tells you to",
    }
    return simple.get(verdict.state, wait)


def _failed_next(verdict: Verdict, target: Target, home: Path) -> str:
    number = one_line(verdict.request_id, 20)
    if verdict.reason == "owner-approved":
        return f"the owner approved request #{number} but the check did not rerun: run {target.command('rerun')}"
    if verdict.reason == "owner-rejected":
        return f"the owner rejected request #{number}: remove that change with a new commit"
    if verdict.reason == "owner-gated" and verdict.request_id is not None:
        return f"the check failed again after the owner approved request #{number}: read the detail above, fix, commit, push"
    if verdict.reason == "owner-gated":
        return (
            "a protected file or the test runner's config changed and no owner request is open for it: "
            "remove that change with a new commit and push"
        )
    return (
        "the detail above is clipped to 240 characters; for the full output run "
        f"{check_command(home, target, verdict.job)}, fix, commit, push"
    )


def _running_next(verdict: Verdict, rerun: str, wait: str, now: int) -> str:
    check = running_check(verdict.job or {})
    since = since_progress_ms(verdict.job, now)
    if check and check.get("current") is not None and since is not None and since >= RERUN_STALL_MS:
        return f"{one_line(check.get('id'), 80)} has not moved for {age(since)}: {rerun}"
    if check and check.get("current") is None:
        return f"{wait}; do not rerun: a step without a count may take up to 30 minutes"
    return wait


def render(verdict: Verdict, target: Target | None, now: int, home: Path) -> str:
    first = f"CI Scope: {verdict.state} — {one_line(verdict.detail, 400)}"
    if target is None:
        return f"{first}\nnext: {NO_TARGET_NEXT}"
    lines = [first, *check_lines(verdict.job, now), f"next: {next_line(verdict, target, now, home)}"]
    return "\n".join(lines)


def render_json(verdict: Verdict, target: Target | None, reply: dict, extra: tuple[int, Path]) -> str:
    now, home = extra
    payload = {
        "state": verdict.state,
        "exitCode": verdict.exit_code,
        "detail": verdict.detail,
        "job": verdict.job,
        "sinceProgressMs": since_progress_ms(verdict.job, now),
        "agentSeenAt": reply.get("agentSeenAt"),
        "stallMs": reply.get("stallMs"),
        "ownerRequests": verdict.owner_requests,
        "next": next_line(verdict, target, now, home) if target else NO_TARGET_NEXT,
    }
    return json.dumps(payload)  # ASCII: stays valid JSON on any terminal encoding
