"""Map the server's jobs reply (and, for a failed job, the owner requests) to one `ci-scope` state. Pure: no I/O."""

from __future__ import annotations

import re

from collections.abc import Callable
from dataclasses import dataclass, field

# Every state of the contract and its exit code. REVIEW and INCOMPLETE are produced from task 12 on.
EXIT_CODES = {
    "PASSED": 0,
    "FAILED": 1,
    "ENVIRONMENT-ERROR": 1,
    "CANCELLED": 1,
    "REJECTED": 1,
    "REVIEW": 1,
    "ERROR": 2,
    "QUEUED": 3,
    "RUNNING": 3,
    "AGENT-OFFLINE": 3,
    "NEEDS-OWNER": 4,
    "NOT-TRACKED": 5,
    "INCOMPLETE": 6,
}
FINAL_STATES = {"PASSED", "FAILED", "ENVIRONMENT-ERROR", "CANCELLED", "REJECTED", "REVIEW", "INCOMPLETE"}
AGENT_OFFLINE_MS = 120_000
RECORDING_MS = 60_000
OWNER_GATE_MARKERS = ("runner-config-changed", "test-build-config-changed")
LoadRequests = Callable[[dict], list[dict]]


@dataclass(frozen=True)
class Verdict:
    """`reason` picks the `next:` line: owner-approved, owner-rejected, owner-gated, recording, not-pushed, or ""."""

    state: str
    detail: str
    job: dict | None = None
    request_id: int | None = None
    reason: str = ""
    owner_requests: list[dict] = field(default_factory=list)

    @property
    def exit_code(self) -> int:
        return EXIT_CODES[self.state]


def current_job(jobs: list[dict]) -> dict | None:
    """The contract's current job: not superseded, newest `createdAt`; if every one is superseded, the newest of all."""
    live = [job for job in jobs if not job.get("superseded")] or jobs
    return max(live, key=lambda job: job.get("createdAt") or 0, default=None)


def owner_gated(report: dict | None) -> bool:
    """The job failed on something only the owner can allow: protected files or the test runner's config."""
    for check in (report or {}).get("checks") or []:
        if check.get("status") != "failed":
            continue
        if check.get("id") == "protected-files" or any(m in str(check.get("detail") or "") for m in OWNER_GATE_MARKERS):
            return True
    return False


def owner_requests_for(job: dict, requests: list[dict]) -> list[dict]:
    """Protected-file requests for exactly this head and pull request (test-edit requests store a digest as head)."""
    return [
        item
        for item in requests
        if item.get("kind") == "protected"
        and item.get("headSha") == job.get("headSha")
        and item.get("pullRequest") == job.get("pullRequest")
    ]


def classify(reply: dict, target: tuple[str, str], now: int, load: LoadRequests, pushed: bool | None) -> Verdict:
    """`target` is (repository, head). `load` fetches the owner requests; it is called only for a failed job."""
    if reply.get("unavailable"):
        return Verdict("ERROR", "the CI Scope server cannot read its job queue right now", reason="server")
    repository, head = target
    recent = reply.get("recent")
    if not isinstance(recent, list) or not all(isinstance(job, dict) for job in recent):
        return Verdict("ERROR", "the server sent a jobs reply this command cannot read", reason="server")
    jobs = [
        job
        for job in recent
        if job.get("headSha") == head and str(job.get("repository", "")).lower() == repository.lower()
    ]
    job = current_job(jobs)
    if job is None:
        if pushed is False:
            return Verdict("NOT-TRACKED", f"commit {head[:7]} is not pushed", reason="not-pushed")
        return Verdict(
            "NOT-TRACKED", "no check for this commit: no pull request, a draft, or the repository is not connected"
        )
    return _job_state(job, reply, now, load)


def _job_state(job: dict, reply: dict, now: int, load: LoadRequests) -> Verdict:
    status, short, report = job.get("status"), str(job.get("headSha", ""))[:7], job.get("report") or {}
    finished = {"succeeded": ("PASSED", "all checks passed"), "cancelled": ("CANCELLED", "the check was cancelled")}
    if status in finished:
        state, words = finished[status]
        return Verdict(state, f"{words} for {short}", job)
    if status == "failed" and report.get("environment"):
        return Verdict("ENVIRONMENT-ERROR", f"the machine failed, not the code ({short})", job)
    if status == "failed":
        return _failed(job, now, load(job))
    if status == "queued":
        return _queued(job, reply, now)
    if status in ("leased", "running"):
        return Verdict("RUNNING", running_detail(job, now), job)
    return Verdict("ERROR", f"the server reported an unknown job status {str(status)[:40]!r}", job)


def _failed(job: dict, now: int, requests: list[dict]) -> Verdict:
    report, short = job.get("report") or {}, str(job.get("headSha", ""))[:7]
    mine = owner_requests_for(job, requests)
    failed = [str(c.get("id")) for c in report.get("checks") or [] if c.get("status") == "failed"]
    # No failed check: the server stopped the run before any check ran, and its summary says why.
    said = re.sub(r"^(?:CI Scope: [A-Z-]+ — )+", "", str(report.get("summary") or ""))
    detail = f"checks failed for {short}: {', '.join(failed)}" if failed else f"the check failed for {short}"
    detail += f": {said}" if said and not failed else ""
    pending = [item for item in mine if item.get("status") == "pending"]
    if pending:
        found = max(pending, key=lambda item: item.get("id") or 0)
        return _owner(job, f"owner request #{found['id']} is pending for {short}", found["id"], mine)
    if not owner_gated(report):
        return Verdict("FAILED", detail, job, owner_requests=mine)
    decided = [item for item in mine if item.get("status") in ("approved", "applied", "rejected")]
    if decided:
        found = max(decided, key=lambda item: item.get("id") or 0)
        return _decided(job, detail, found, mine)
    completed = report.get("completedAt")
    if isinstance(completed, int) and now - completed < RECORDING_MS:
        return _owner(job, f"the owner request for {short} is being recorded", None, mine)
    return Verdict("FAILED", detail, job, reason="owner-gated", owner_requests=mine)


def _owner(job: dict, detail: str, request_id: int | None, mine: list[dict]) -> Verdict:
    reason = "" if request_id is not None else "recording"
    return Verdict("NEEDS-OWNER", detail, job, request_id, reason, mine)


def _decided(job: dict, detail: str, found: dict, mine: list[dict]) -> Verdict:
    completed, decided = (job.get("report") or {}).get("completedAt"), found.get("decidedAt")
    if found["status"] == "rejected":
        return Verdict("FAILED", detail, job, found["id"], "owner-rejected", mine)
    updated = job.get("updatedAt")
    # completedAt is the Mac's clock, decidedAt the server's: updatedAt (server clock) guards against clock skew.
    server_before = not isinstance(updated, int) or (isinstance(decided, int) and updated < decided)
    if isinstance(completed, int) and isinstance(decided, int) and completed < decided and server_before:
        return Verdict("FAILED", detail, job, found["id"], "owner-approved", mine)
    # The rerun after the approval already ran and failed again: no rerun hint, or an agent would loop.
    return Verdict("FAILED", detail, job, found["id"], "owner-gated", mine)


def _queued(job: dict, reply: dict, now: int) -> Verdict:
    seen = reply.get("agentSeenAt")
    if not isinstance(seen, int) or now - seen > AGENT_OFFLINE_MS:
        since = "since the server restarted" if not isinstance(seen, int) else f"for {age(now - seen)}"
        return Verdict("AGENT-OFFLINE", f"queued, but the Mac agent has not been heard from {since}", job)
    queued, active = int(reply.get("queued") or 0), int(reply.get("active") or 0)
    jobs = "job" if queued == 1 else "jobs"
    return Verdict("QUEUED", f"{queued} {jobs} queued, {active} running on the Mac", job)


def running_check(job: dict) -> dict | None:
    return next((item for item in job.get("progress") or [] if item.get("state") == "running"), None)


def since_progress_ms(job: dict | None, now: int) -> int | None:
    at = (job or {}).get("progressAt")
    return now - at if isinstance(at, int) else None


def running_detail(job: dict, now: int) -> str:
    check = running_check(job)
    if check is None:
        done = sum(1 for item in job.get("progress") or [] if item.get("state") in ("passed", "failed"))
        if done:
            return f"{done} checks finished, the next one is starting for {str(job.get('headSha', ''))[:7]}"
        return f"the check is starting for {str(job.get('headSha', ''))[:7]}"
    since = since_progress_ms(job, now)
    last = f", last progress {age(since)} ago" if since is not None else ""
    return f"{check.get('id')} {check.get('step') or ''} {counts(check)}".replace("  ", " ").strip() + last


def counts(check: dict) -> str:
    # Only numbers: a string from a hostile reply could add a verdict or next: line.
    current, total = (n if isinstance(n, int) else None for n in (check.get("current"), check.get("total")))
    if current is None and total is None:
        return ""
    about = "\u2248" if check.get("approx") is True else ""  # part of the total is remembered, not listed
    return f"[{'?' if current is None else current}{'' if total is None else f'/{about}{total}'}]"


def age(ms: int) -> str:
    seconds = max(ms, 0) // 1000
    if seconds < 120:
        return f"{seconds}s"
    if seconds < 7200:
        return f"{seconds // 60}m{seconds % 60:02d}s"
    return f"{seconds // 3600}h{seconds % 3600 // 60:02d}m"
