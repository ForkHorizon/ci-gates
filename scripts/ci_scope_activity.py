"""Live progress for the CI Scope agent: which gate runs and what it is doing, as one JSON event per stderr line.

Silent unless the agent asks (CI_SCOPE_ACTIVITY=1), so people and git hooks never see it. Gates already print
`::ci-scope-progress:: {json}` markers (see _progress.py); the runner captures their output to a file, so this
module reads new lines from that file while the command runs and relays the markers.
"""

from __future__ import annotations

import json
import os
import re
import sys
import threading
from pathlib import Path

try:
    from _progress import redact
except ModuleNotFoundError:
    from ._progress import redact

MARKER = "::ci-scope-progress::"
# The check whose command is running (markers are credited to it) and, when the check runs several commands,
# which one ("cargo clippy 2/3"): that stays the step, so the bar only ever counts what the command itself reports.
CURRENT = {"check": "", "command": ""}
MAX_PENDING = 4096  # a longer unfinished line is no progress line; keeping it would grow without bound
POLL_SECONDS = 1.0


def emit(event: dict) -> None:
    if os.environ.get("CI_SCOPE_ACTIVITY") == "1":
        print("@@activity " + json.dumps(event, ensure_ascii=False), file=sys.stderr, flush=True)


def parse_marker(line: str) -> dict | None:
    """The progress payload of one output line, or None when the line is not a marker."""
    text = line.strip()
    if not text.startswith(MARKER):
        return None
    data = text[len(MARKER) :].replace("%0A", "\n").replace("%0D", "\r").replace("%25", "%")
    try:
        payload = json.loads(data)
    except ValueError:
        return None
    return payload if isinstance(payload, dict) and isinstance(payload.get("step"), str) else None


def marker_event(check: str, payload: dict) -> dict:
    step, detail = payload["step"], payload.get("detail")
    if CURRENT["command"]:
        step, detail = CURRENT["command"], " · ".join(filter(None, [payload["step"], detail]))
    event = {"check": check, "state": "running", "step": redact(step, field="step")}
    for key in ("current", "total"):
        if key in payload:
            event[key] = payload[key]
    if detail:
        event["detail"] = redact(detail, field="detail")
    return event


# One finished test per matching line, whatever the runner: (runner name, pattern of a finished test).
FINISHED = (
    ("cargo test", re.compile(r"^test \S.* \.\.\. (?:ok|FAILED|ignored)\b")),
    ("go test", re.compile(r"^--- (?:PASS|FAIL|SKIP): ")),  # indented lines are subtests
    ("unittest", re.compile(r"^\S.* \.\.\. (?:ok|FAIL|ERROR|skipped\b|expected failure|unexpected success)")),
    ("xcodebuild", re.compile(r"^Test [Cc]ase '.*' (?:passed|failed|skipped)")),
    # Not issues, not the run's summary.
    ("swift test", re.compile(r"^[✔✘] Test (?!run with ).* (?:passed|failed) after |^➜ Test .* skipped")),
    ("node test", re.compile(r"^(?:ok|not ok) \d+ - |^[✔✖﹣⚠] .* \(\d[\d.]*ms\)")),  # not eslint's "✖ 2 problems (0"
)
# Of those, the tests whose body never ran or whose failure does not count: Rust #[ignore], go t.Skip, unittest
# skips and expected failures, XCTSkip, disabled swift tests, node's skip and todo (its spec reporter marks them
# by the symbol alone when a reason is given). They finish the run's count but are not passed tests.
SKIPPED = re.compile(
    r" \.\.\. (?:ignored|skipped|expected failure)\b|^--- SKIP: |^Test [Cc]ase '.*' skipped|^➜ Test "
    r"|^(?:not )?ok \d+ - .* # (?:SKIP|TODO)\b|^[﹣⚠] "
)
# Runners counted from the summary that closes their run, because they print no line per test when their output
# is not a terminal. vitest: "Tests  5 failed | 9 passed | 2 skipped (16)". pytest: "== 2 passed, 1 skipped in 0.01s ==".
VITEST_SUMMARY = re.compile(r"^\s*Tests\s+(?P<parts>\d+ \w+.*)\((?P<count>\d+)\)\s*$")
PYTEST_SUMMARY = re.compile(r"^(?:=+ )?(?P<parts>\d+ [a-z]+[a-z, \d]*) in \d[\d.]*s(?: \([\d:]+\))?(?: =+)?$")
RESULT = re.compile(r"(\d+) ([a-z]+(?: [a-z]+)*)")
PYTEST_RAN, PYTEST_SKIPPED = {"passed", "failed", "xpassed"}, {"skipped", "xfailed"}
COLOR = re.compile(r"\x1b\[[0-9;]*m")
MAX_SUMMARY = 400  # no summary is longer; a longer line would only cost the patterns above time


def summary(line: str) -> tuple[str, int, int] | None:
    """(runner, finished tests, how many of them were skipped) when `line` closes a vitest or pytest run."""
    if len(line) > MAX_SUMMARY:
        return None
    plain = COLOR.sub("", line)
    found = VITEST_SUMMARY.match(plain)
    if found:  # whatever is neither passed nor failed (skipped, todo) did not run
        ran = sum(int(count) for count, label in RESULT.findall(found["parts"]) if label in {"passed", "failed"})
        return "vitest", int(found["count"]), max(0, int(found["count"]) - ran)
    found = PYTEST_SUMMARY.match(plain)
    if not found:
        return None
    counts = {label: int(count) for count, label in RESULT.findall(found["parts"])}
    skipped = sum(counts.get(label, 0) for label in PYTEST_SKIPPED)
    return "pytest", skipped + sum(counts.get(label, 0) for label in PYTEST_RAN), skipped


def finished_runner(line: str) -> str | None:
    """The runner whose finished test `line` reports, or None."""
    return next((runner for runner, pattern in FINISHED if pattern.match(line)), None)


CARGO_BINARY = re.compile(r"^\s+(?:Running (?:unittests )?(?P<path>\S+)|Doc-tests (?P<crate>\S+))")

# Compiler progress, so a build is not a blank row: (step, pattern with current, total and detail groups).
BUILDING = (
    ("cargo build", re.compile(r"^\s*Building \[[^\]]*\] (?P<current>\d+)/(?P<total>\d+): (?P<detail>.*?)\s*$")),
    # SwiftPM finds more work as it builds, so its [n/N] total grows: only the file is shown. Its verbs keep
    # yarn's "[1/4] Resolving packages" and ninja's "[12/40] Building CXX object" out.
    (
        "swift build",
        re.compile(r"^\[\d+/\d+\] (?P<detail>(?:Compiling|Linking|Emitting|Write|Planning|Applying|Copying)\b.*)$"),
    ),
    ("xcodebuild", re.compile(r"^(?:CompileSwift|SwiftCompile) \S+ \S+ .*?(?P<detail>[^\s/]+\.swift)\b")),
    ("xcodebuild", re.compile(r"^CompileC \S+ (?P<detail>\S+\.(?:mm?|c|cpp))\b")),  # object file first, then source
)


def building(line: str) -> dict | None:
    """The compile step one output line reports, with file paths cut to their names."""
    for step, pattern in BUILDING:
        found = pattern.match(line)
        if found:
            parts = found.groupdict()
            payload = {"step": step, "detail": " ".join(Path(word).name for word in parts["detail"].split())}
            if parts.get("total") and int(parts["current"]) <= int(parts["total"]):
                payload.update(current=int(parts["current"]), total=int(parts["total"]))
            return payload
    return None


SHELL_SETUP = {"export", "cd", "set", "source", ".", "pushd", "unset"}
ASSIGNMENT = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=")


def _shell_label(script: str) -> str:
    """A project's shell command named by its first real step, past `export`/`cd`, `env` and `NAME=value`."""
    for segment in re.split(r"&&|\|\||;|\|", script):
        words = segment.replace("(", " ").replace(")", " ").split()
        while words and (words[0] == "env" or ASSIGNMENT.match(words[0])):
            words = words[1:]
        if words and words[0] not in SHELL_SETUP:
            return command_label(words)
    return "command"


def _python_label(arguments: list[str]) -> str:
    """`python -c ...` → python, `-m pytest` → pytest, a gate script → its name and stage."""
    if arguments[0] == "-c":
        return "python"
    if arguments[0] == "-m" and len(arguments) > 1:
        return arguments[1]
    name, rest = Path(arguments[0]).stem, arguments[1:]
    return f"{name} {rest[rest.index('--stage') + 1]}" if "--stage" in rest[:-1] else name


def command_label(command: list[str]) -> str:
    """A short name for a check's command: "ruff check", "go vet (agent)", "swift-quality-gate build", "swift test"."""
    if not command:
        return "command"
    if command[:2] == ["sh", "-c"] and len(command) > 4:  # go-quality runs each tool inside its module directory
        module = Path(command[3]).name
        return f"{command_label(command[4:])} ({module})" if module else command_label(command[4:])
    if len(command) == 3 and Path(command[0]).name in {"sh", "bash", "zsh"} and command[1] == "-c":
        return _shell_label(command[2])
    name = Path(command[0]).name
    rest = command[1:]
    if name.startswith("python") and rest:
        return _python_label(rest)
    if name == "node" and rest:
        return Path(rest[0]).stem
    return " ".join([name, *(word for word in rest[:1] if re.fullmatch(r"[a-z][a-z-]*", word))])


def command_step(check: str, index: int, total: int, command: list[str]) -> None:
    """Tells the agent which of a check's commands starts now ("ruff check 1/2"; no count when it is the only one).
    The position is part of the step text, so the bar only counts what the command reports itself."""
    label = command_label(command)
    CURRENT["command"] = f"{label} {index}/{total}" if total > 1 else ""
    emit({"check": check, "state": "running", "step": CURRENT["command"] or label})


def without_redraws(text: str) -> str:
    """Output without the progress lines a tool redrew in place (cargo's build bar ends each with a bare \r):
    of each line only what follows its last bare \r. Linear, so one endless line cannot stall it."""
    if "\r" not in text:
        return text
    lines = []
    for line in text.split("\n"):
        crlf = line.endswith("\r")
        lines.append(line[: -1 if crlf else None].rsplit("\r", 1)[-1] + ("\r" if crlf else ""))
    return "\n".join(lines)


def listen_env(command: list[str], env: dict[str, str]) -> dict[str, str]:
    """Makes the tools a command runs report progress: pytest "test n of total", cargo its build bar."""
    if os.environ.get("CI_SCOPE_ACTIVITY") != "1":
        return env
    env.setdefault("CARGO_TERM_PROGRESS_WHEN", "always")  # also when the output is a file, not a terminal
    env.setdefault("CARGO_TERM_PROGRESS_WIDTH", "200")
    if any("pytest" in part for part in command):
        env["CI_SCOPE_PYTEST_PROGRESS"] = "1"
        env["PYTEST_ADDOPTS"] = f"{env.get('PYTEST_ADDOPTS', '')} -p ci_scope_pytest_progress".strip()
        env["PYTHONPATH"] = os.pathsep.join(filter(None, [str(Path(__file__).resolve().parent), env.get("PYTHONPATH")]))
    return env


class TestCounter:
    """Counts the finished tests in a command's output, so any project's test run can show "n done (of total)".

    The total is the whole run's, known before the first test ends (cargo_test_total lists cargo's tests up front),
    or none: cargo announces each binary's tests only when that binary starts, and a total that changes while
    the run goes on is worse than none. The detail names the cargo binary that is running."""

    __test__ = False  # not a pytest test class

    def __init__(self, total: int | None = None) -> None:
        self.done, self.total, self.runner, self.binary, self.previous = 0, total or 0, "", "", ""
        self.skipped = 0  # of `done`: finished without running (ignored, skipped, todo)

    def feed(self, line: str) -> dict | None:
        binary = CARGO_BINARY.match(line)
        if binary:
            self.binary = Path(binary["path"]).name if binary["path"] else f"doc-tests {binary['crate']}"
            return None
        compiled = building(line)
        if compiled:
            return compiled
        runner, count, skipped = summary(line) or (finished_runner(line), 1, int(bool(SKIPPED.search(line))))
        # node's closing "failing tests:" list repeats each failure under a "test at <file>:<line>" line.
        recap, self.previous = self.previous.startswith("test at "), line
        if not runner or (runner == "node test" and recap):
            return None
        self.done, self.skipped, self.runner = self.done + count, self.skipped + skipped, runner
        if runner == "pytest":  # its plugin already reports live, with pytest's own total: no second total
            return None
        payload = {"step": runner, "current": self.done}
        if runner == "cargo test" and self.binary:
            payload["detail"] = self.binary
        if self.total >= self.done:  # a total below the count would be a lie; show the count alone
            payload["total"] = self.total
        return payload


class MarkerTail:
    """Relays the markers a running command writes to its output file `fd`; `stop()` after the command ends."""

    def __init__(self, fd: int, total: int | None = None) -> None:
        self.fd, self.offset, self.pending = fd, 0, b""
        self.counter = TestCounter(total)
        self.done = threading.Event()
        self.thread = threading.Thread(target=self._run, daemon=True)

    def __enter__(self):
        if os.environ.get("CI_SCOPE_ACTIVITY") == "1":
            self.thread.start()
        return self

    def __exit__(self, *_: object) -> None:
        self.done.set()
        if self.thread.is_alive():
            self.thread.join()
        elif self.thread.ident is None:  # nobody listens live (git hook, CLI): still count the tests once at the end
            self._read()

    def _run(self) -> None:
        while True:
            finished = self.done.wait(POLL_SECONDS)
            self._read()  # one last pass after the command ended, so the final marker is not lost
            if finished:
                return

    def _read(self) -> None:
        chunk = os.pread(self.fd, 1 << 16, self.offset)
        while chunk:
            self.offset += len(chunk)
            self.pending += chunk.replace(b"\r", b"\n")  # cargo redraws its bar with \r
            *lines, self.pending = self.pending.split(b"\n")
            self.pending = self.pending[-MAX_PENDING:]
            last = None
            for raw in lines:
                text = raw.decode("utf-8", errors="replace")
                payload = parse_marker(text)
                if payload and payload["step"] == "pytest":
                    self.counter.total = 0  # pytest's own total is on screen: no remembered one beside it
                payload = payload or self.counter.feed(text)
                last = payload or last
            if last:  # only the newest of a burst: the screen cannot show more than that anyway
                emit(marker_event(CURRENT["check"], last))
            chunk = os.pread(self.fd, 1 << 16, self.offset)
