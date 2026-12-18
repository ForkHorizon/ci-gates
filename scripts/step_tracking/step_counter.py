"""The live count of one step of a check, worded for the agent against the whole check's total.

Tests read "tests 120/458" with the step and runner as detail (`approx` when part of the total is remembered, not
listed); a compiler's bar reads "build 220/222", never like a test count. The step's typed runner adds what the
plain counter cannot know: vitest's per-file lines, unittest's closing "Ran N tests", gradle's test lines and reports.
"""

from __future__ import annotations

import re
import time
from pathlib import Path

try:
    from _progress import redact
    from step_tracking.ci_scope_activity import CURRENT, TestCounter, building, marker_event
    from step_tracking.runner_lines import COLOR, finished_runner, summary
except ModuleNotFoundError:
    from .._progress import redact
    from .ci_scope_activity import CURRENT, TestCounter, building, marker_event
    from .runner_lines import COLOR, finished_runner, summary

# vitest without a terminal: " \u2713 a.test.ts (12 tests | 2 skipped) 30ms", " \u276f b.test.ts (3 tests | 1 failed)"
VITEST_FILE = re.compile(
    r"^\s*[\u2713\u276f\u00d7\u2193] \S.*? \((?P<count>\d{1,9}) tests?(?P<parts>(?: \| \d+ \w+)*)\)"
)
VITEST_SKIPPED = re.compile(r"(\d+) (?:skipped|todo)\b")
UNITTEST_RAN = re.compile(r"^Ran (\d+) tests? in ")
UNITTEST_SKIPPED = re.compile(r"^(?:OK|FAILED) \(.*\bskipped=(\d+)")
GRADLE_LINE = re.compile(r"^\S.* > .+ (?P<result>PASSED|FAILED|SKIPPED)$")  # testLogging's per-test lines
GRADLE_SUITE = re.compile(rb"<testsuite\b[^>]*>")
GRADLE_COUNT = re.compile(rb'\b(tests|skipped)="(\d+)"')
MAX_COUNT = 1_000_000_000  # a count printed by a test is believed up to this; the server takes safe integers only
GRADLE_EVERY = 5.0  # seconds between looks at the report files
GRADLE_DEPTH = 4  # build/, app/build/, libs/x/build/, android/libs/x/build/


def gradle_reports(root: Path, since: float) -> tuple[int, int]:
    """(tests, skipped) in the JUnit reports gradle wrote under `root` since `since` (one file per test class)."""
    tests = skipped = 0
    for depth in range(GRADLE_DEPTH):
        for path in root.glob("*/" * depth + "build/test-results/*/TEST-*.xml"):
            try:
                if path.is_symlink() or not path.is_file() or path.stat().st_mtime < since:
                    continue
                with path.open("rb") as file:
                    tag = GRADLE_SUITE.search(file.read(4096))
            except OSError:
                continue
            counts = dict(GRADLE_COUNT.findall(tag.group())) if tag else {}
            tests += int(counts.get(b"tests", 0))
            skipped += int(counts.get(b"skipped", 0))
    return tests, skipped


def _count(value: object) -> bool:
    return isinstance(value, int) and not isinstance(value, bool) and 0 <= value <= MAX_COUNT


class StepCounter(TestCounter):
    """Counts the step that `plan` is running, on top of the tests its earlier steps counted."""

    def __init__(self, plan, root: Path, label: str = "") -> None:
        super().__init__(plan.step_total())
        self.plan, self.root, self.label, self.typed = plan, root, label or plan.step_name(), plan.step_runner()
        self.files = (0, 0)  # vitest: tests and skips counted from per-file lines, until its summary replaces them
        self.verbose, self.ran = False, False  # unittest: printed a line per test / counted from "Ran N tests"
        self.gradle_lines, self.started, self.looked = (0, 0), time.time(), 0.0
        self.session: tuple[int, int] | None = None  # pytest: (count before its session, its own count)
        self.shown = 0  # the highest count of this step shown so far

    def feed(self, line: str) -> dict | None:
        compiled = building(line)
        if compiled:
            parts = [self.label, compiled.get("detail", "")]
            event = {"step": "build", **{key: compiled[key] for key in ("current", "total") if key in compiled}}
            return self._event(event, parts)
        typed = {"vitest": self._vitest, "unittest": self._unittest, "gradle": self._gradle_line}.get(self.typed)
        handled, payload = typed(line) if typed else (False, None)
        if handled:
            return payload
        payload = super().feed(line)
        return self.tests_event(payload.get("detail", "")) if payload else None

    def marker(self, payload: dict) -> dict:
        """A marker line from the output: anything may print one, so it is rewritten for the running check."""
        current, total = payload.get("current"), payload.get("total")
        if payload["step"] == "pytest" and _count(current):  # the plugin's own n of total, for its own session
            if self.session is None or current < self.session[1]:  # a new session starts on what the step counted
                self.session = (max(self.done, self.shown), 0)
            self.session = (self.session[0], current)
            if _count(total) and self.session[0] == 0:  # the step's first session: its total is the step's
                self.plan.adopt(total)
            return self.tests_event("", self.session[0] + current)
        kept = {"step": payload["step"], "detail": payload.get("detail"), "current": current, "total": total}
        valid = {"current": _count(current), "total": _count(total), "detail": isinstance(kept["detail"], str)}
        return marker_event(CURRENT["check"], {key: value for key, value in kept.items() if valid.get(key, True)})

    def event(self, payload: dict) -> dict:
        return payload  # built here: `marker` rewrote what came from the output

    def tick(self, _final: bool = False) -> dict | None:
        if self.typed != "gradle" or (not _final and time.monotonic() - self.looked < GRADLE_EVERY):
            return None
        self.looked = time.monotonic()
        return self._gradle(*gradle_reports(self.root, self.started))

    def _vitest(self, line: str) -> tuple[bool, dict | None]:
        found = VITEST_FILE.match(COLOR.sub("", line))
        if found:
            count, skipped = int(found["count"]), sum(map(int, VITEST_SKIPPED.findall(found["parts"])))
            self.done, self.skipped, self.runner = self.done + count, self.skipped + skipped, "vitest"
            self.files = (self.files[0] + count, self.files[1] + skipped)
            return True, self.tests_event()
        if (summary(line) or ("",))[0] == "vitest":  # the summary counts every file again: it replaces them
            self.done, self.skipped, self.files = self.done - self.files[0], self.skipped - self.files[1], (0, 0)
        return False, None

    def _unittest(self, line: str) -> tuple[bool, dict | None]:
        self.verbose = self.verbose or finished_runner(line) == "unittest"
        ran, skips = UNITTEST_RAN.match(line), UNITTEST_SKIPPED.match(line)
        if ran and not self.verbose:  # without -v unittest prints no line per test: its closing count is all
            self.done, self.ran, self.runner = self.done + int(ran[1]), True, "unittest"
            return True, self.tests_event()
        if skips and self.ran:
            self.skipped += int(skips[1])
            return True, None
        return False, None

    def _gradle_line(self, line: str) -> tuple[bool, dict | None]:
        found = GRADLE_LINE.match(line)
        if not found:
            return False, None
        tests, skipped = self.gradle_lines
        self.gradle_lines = (tests + 1, skipped + (found["result"] == "SKIPPED"))
        return True, self._gradle(*self.gradle_lines)

    def _gradle(self, tests: int, skipped: int) -> dict | None:
        """Lines and reports count the same tests; whichever has seen more is the count."""
        if tests <= self.done:
            return None
        self.done, self.skipped, self.runner = tests, skipped, "gradle"
        return self.tests_event()

    def tests_event(self, detail: str = "", current: int | None = None) -> dict:
        own = self.done if current is None else current
        if self.typed == "vitest":
            own -= self.skipped  # `vitest list` leaves skipped tests out: a vitest step counts the tests that ran
        self.shown = max(self.shown, own)
        count = self.plan.done + own
        event, whole = {"step": "tests"}, self.plan.total()
        about = "\u2248" if self.plan.approx() else ""
        if own <= 0 < count:  # a later step that counted nothing yet: no count to look stalled, no [0/total] reset
            detail = " · ".join(filter(None, [f"{count}{f'/{about}{whole}' if whole else ''} so far", detail]))
        elif whole is not None and whole >= count:  # a total below the count would be a lie; show the count alone
            event.update(total=whole, **({"approx": True} if about else {}))
        if own > 0:
            event["current"] = count
        runner = self.typed if self.typed not in {"other", self.label} else self.runner
        return self._event(event, [self.label, runner if runner != self.label else "", detail])

    def _event(self, event: dict, parts: list[str]) -> dict:
        detail = " · ".join(part for part in parts if part)
        event = {"check": CURRENT["check"], "state": "running", **event}
        return {**event, "detail": redact(detail, field="detail")} if detail else event
