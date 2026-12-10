"""The result item of one check and the one-line verdict of a run."""

from __future__ import annotations

try:
    from failure_digest import digest
except ModuleNotFoundError:
    from .failure_digest import digest

MAX_DETAIL = 160
MAX_RAW_DETAIL = 4_000


def clip(text: str, limit: int = MAX_DETAIL) -> str:
    flat = " ".join(text.split())
    if len(flat) <= limit:
        return flat
    # The cause of a failed command is at the end of its output, so keep the tail and only a short head.
    head = limit // 4
    return flat[:head] + "…" + flat[len(flat) - (limit - head - 1) :]


PROTECTED_HINT = " | Protected files need the owner's approval: push the branch and open a PR, then approve it in the CI Scope Inbox."


def verdict_line(results: list[dict]) -> str:
    # A skipped check did not run: the server fails it when required, so it is not a pass here either.
    failed = [item for item in results if item["status"] in {"failed", "skipped"}]
    ran = [item for item in results if item["status"] in {"passed", "failed"}]
    if failed:
        shown = "; ".join(f"{item['id']}: {clip(item['detail'] or 'failed')}" for item in failed[:3])
        more = f" (+{len(failed) - 3} more)" if len(failed) > 3 else ""
        hint = PROTECTED_HINT if any(item["id"] == "protected-files" or item.get("deferred") for item in failed) else ""
        return f"CI Scope: FAILED — {shown}{more}{hint}"
    if not ran:
        return "CI Scope: FAILED — no check produced a result"
    return f"CI Scope: PASSED — {len(ran)} of {len(results)} checks passed"


def tests_passed(done: int, expected: int) -> str:
    """How many tests a passing check ran, and how many fewer than listed or than its last passing run."""
    if not done:
        return ""
    if done < expected:
        return f"{done} of {expected} tests passed: {expected - done} fewer than expected"
    return f"{done} tests passed"


def check_result(check_id: str, outcome: int, output: str, tests: tuple[int, int] = (0, 0)) -> dict:
    """The result item for one check. A pass says how many tests ran; a failure carries a digest line, or a cleaned
    excerpt when no format matched."""
    if outcome == 0:
        return {"id": check_id, "status": "passed", "detail": tests_passed(*tests)}
    found = digest(output)
    if found.structured:
        return {"id": check_id, "status": "failed", "detail": found.line()}
    # Unstructured: `excerpt` is for an optional model step on the agent and never leaves the agent's machine.
    return {
        "id": check_id,
        "status": "failed",
        "detail": found.excerpt[-MAX_RAW_DETAIL:],
        "unstructured": True,
        "excerpt": found.excerpt,
    }
