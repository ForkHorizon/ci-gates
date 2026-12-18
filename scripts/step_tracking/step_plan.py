"""A check's commands as steps whose test count is known before the first one runs.

A project's tests lane is a list of typed steps `{name, runner, command}` (a config saved before steps existed has one
command: one `other` step named "tests"); every other check's commands are `other` steps named by their label. Each
step's total is asked from its runner (step_listing) just before the step runs, so an earlier step may install what
the listing needs; until then, and for runners that cannot tell, it is the count of its last finished run on this
machine, remembered by repository, lane and step name (a red run may raise it, never lower it). The check counts
against the sum.
"""

from __future__ import annotations

import shlex
from collections.abc import Callable
from dataclasses import dataclass, field
from pathlib import Path

try:
    from step_tracking.ci_scope_activity import CURRENT, command_label, emit
    from step_tracking.remembered_total import remember_count, remembered_count, step_key
    from step_tracking.step_counter import StepCounter
    from step_tracking.step_listing import listed_count, whole_step
except ModuleNotFoundError:
    from .ci_scope_activity import CURRENT, command_label, emit
    from .remembered_total import remember_count, remembered_count, step_key
    from .step_counter import StepCounter
    from .step_listing import listed_count, whole_step

RUNNERS = ("cargo", "pytest", "unittest", "vitest", "node", "go", "swift", "xcodebuild", "gradle", "other")
ACTIVE: dict = {"plan": None}  # the plan of the check whose command runs now; run_command counts against it


def lane_steps(tests: dict) -> list[dict]:
    """The typed steps of a server tests lane; one bare command is one `other` step named "tests"."""
    steps = tests.get("steps")
    if not isinstance(steps, list) or not steps:
        return [{"name": "tests", "runner": "other", "command": str(tests["command"])}]
    return [
        {
            "name": str(step["name"]),
            "runner": step["runner"] if step.get("runner") in RUNNERS else "other",
            "command": str(step["command"]),
        }
        for step in steps
    ]


def check_steps(spec, commands: list[list[str]]) -> tuple[str, list[dict]]:
    """(lane, steps) of a check: the tests lane's typed steps, else one `other` step per command."""
    steps = spec.params.get("steps") if spec.type == "project-tests" else None
    if steps and len(steps) == len(commands):
        return "tests", steps
    labels = [command_label(command) for command in commands]
    names = [f"{label} {index}/{len(labels)}" if len(labels) > 1 else label for index, label in enumerate(labels, 1)]
    return ("tests" if spec.type == "project-tests" else spec.id), [{"name": name, "runner": "other"} for name in names]


def _shell_text(command: list[str]) -> str:
    """A step's command as one shell script: its own text when it is `sh -c`, else its words quoted."""
    return (
        command[-1] if command[:2] in (["/bin/sh", "-c"], ["sh", "-c"]) and len(command) == 3 else shlex.join(command)
    )


@dataclass
class StepPlan:
    repository: str
    lane: str
    steps: list[dict]
    totals: list[int | None] = field(default_factory=list)  # per step: listed, else remembered, else unknown
    listed: list[bool] = field(default_factory=list)
    done: int = 0  # tests counted by the steps that already ran
    index: int = 0
    commands: list[list[str]] = field(default_factory=list)
    env_for: Callable[[list[str]], dict] | None = None

    def key(self, index: int) -> str:
        return step_key(self.repository, self.lane, self.steps[index]["name"])

    def prepare(self, commands: list[list[str]], env_for: Callable[[list[str]], dict]) -> None:
        """Every step starts with its remembered count; `begin` asks the runner for the exact one."""
        self.commands, self.env_for = commands, env_for
        self.totals = [remembered_count(self.key(index)) for index in range(len(self.steps))]
        self.listed = [False] * len(self.steps)

    def _list(self, root: Path) -> None:
        command, runner = self.commands[self.index], self.step_runner()
        before, text = (self.totals[self.index], self.listed[self.index]), _shell_text(command)
        if runner == "other":  # a bare command, as saved before steps: its cargo test is still counted up front
            listed = listed_count("cargo", text, root, self.env_for(command), StepCounter(self, root))
        else:
            emit({"check": CURRENT["check"], "state": "running", "step": "counting tests", "detail": self.step_name()})
            listed = listed_count(runner, text, root, self.env_for(command), StepCounter(self, root))
        if listed is not None:
            self.totals[self.index], self.listed[self.index] = listed, True
        else:  # a failed listing may have announced a total on its way (pytest's plugin): it does not count
            self.totals[self.index], self.listed[self.index] = before

    def total(self) -> int | None:
        return None if None in self.totals else sum(self.totals)

    def approx(self) -> bool:
        """Part of the total is a remembered count, not one the runner listed. A remembered 0 (a step that runs no
        tests, such as a version check) does not make it approximate."""
        return any(total and not listed for total, listed in zip(self.totals, self.listed, strict=True))

    def step_name(self) -> str:
        return self.steps[self.index]["name"]

    def step_runner(self) -> str:
        return self.steps[self.index].get("runner", "other")

    def step_total(self) -> int | None:
        return self.totals[self.index] if self.index < len(self.totals) else None

    def exact_total(self) -> int | None:
        """The step's total when its runner listed it: what a passing run may be held against."""
        return self.step_total() if self.index < len(self.listed) and self.listed[self.index] else None

    def begin(self, index: int, root: Path) -> None:
        """Step `index` starts: its runner is asked for its total, then the whole count so far is shown."""
        self.index, ACTIVE["plan"] = index, self
        if self.lane == "tests":
            CURRENT["command"] = ""  # the listing's build bar stays a build, not the step's test count
        if self.commands:
            self._list(root)
        if self.lane == "tests":
            CURRENT["command"] = self.step_name()
            emit(StepCounter(self, root).tests_event())

    def adopt(self, total: int) -> None:
        """The runner announced the step's total while running (pytest's plugin): as good as a listing, when that
        runner is the whole step (a step that runs pytest twice, or another runner too, keeps its own total)."""
        command = self.commands[self.index] if self.index < len(self.commands) else None
        if command and whole_step("pytest", _shell_text(command)):
            self.totals[self.index], self.listed[self.index] = total, True

    def end(self, code: int, done: int, skipped: int = 0) -> None:
        """Step finished with `code` after counting `done` tests. A run that never really ran (126, 127: not runnable;
        a signal or the time limit killed it) is not remembered; a red run may have stopped early, so it only raises
        the count; a green run that counted nothing (gradle up to date, a runner printing no count) keeps it. For the
        rest of the check the finished step's total is exactly what it counted (a vitest step: without its skips,
        which `vitest list` leaves out)."""
        if self.step_runner() == "vitest":
            done = max(0, done - skipped)
        self.done += done
        if self.index < len(self.totals):
            self.totals[self.index], self.listed[self.index] = done, True
        before = remembered_count(self.key(self.index))
        if 0 <= code < 126 and (done > (before or 0) or (code == 0 and (done or not before))):
            remember_count(self.key(self.index), done)
