"""The result item of one check and the one-line verdict of a run."""

from __future__ import annotations

try:
    from workflow_progress.failure_digest import digest
except ModuleNotFoundError:
    from ..workflow_progress.failure_digest import digest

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


COUNT_UNKNOWN = "test count unknown: no test result was recognised in the output"


def tests_passed(done: int, expected: int, skipped: int = 0) -> str:
    """How many tests a passing check passed and skipped (`done` is both together), and how many fewer finished
    than its runner listed (a bare command outside a check: than its last passing run)."""
    if not done:
        return ""
    passed = f"{done - skipped} of {expected}" if done < expected else str(done - skipped)
    fewer = f": {expected - done} fewer than expected" if done < expected else ""
    return f"{passed} tests passed{f', {skipped} skipped' if skipped else ''}{fewer}"


tests_passed.__test__ = False  # imported into a test module it is not a test: pytest collects names starting "test"


def check_result(check_id: str, outcome: int, output: str, tests: tuple[int, ...] = (0, 0), gate: str = "") -> dict:
    """The result item for one check. A pass says how many tests ran; a failure carries a digest line, or a cleaned
    excerpt when no format matched. `gate`: the check's type when a gate's own script wrote it."""
    if outcome == 0:
        return {"id": check_id, "status": "passed", "detail": tests_passed(*tests)}
    found = digest(output, gate)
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
