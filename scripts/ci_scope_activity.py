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

MARKER = "::ci-scope-progress::"
CURRENT = {"check": ""}  # the check whose command is running; markers are credited to it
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
    event = {"check": check, "state": "running", "step": payload["step"]}
    for key in ("current", "total", "detail"):
        if key in payload:
            event[key] = payload[key]
    return event


# One finished test per matching line, whatever the runner: (runner name, pattern of a finished test).
FINISHED = (
    ("cargo test", re.compile(r"^test \S.* \.\.\. (?:ok|FAILED|ignored)\b")),
    ("go test", re.compile(r"^\s*--- (?:PASS|FAIL|SKIP): ")),
    ("unittest", re.compile(r"^\S.* \.\.\. (?:ok|FAIL|ERROR|skipped\b)")),
    ("xcodebuild", re.compile(r"^Test [Cc]ase '.*' (?:passed|failed)")),
    ("swift test", re.compile(r"^[✔✘] Test .* (?:passed|failed)")),
    ("node test", re.compile(r"^\s*(?:ok|not ok) \d+ - |^\s*[✔✖] .* \(\d")),
)
ANNOUNCED = re.compile(r"^running (\d+) tests?$")  # cargo says how many tests a binary will run before it runs them

# Compiler progress, so a build is not a blank row: (step, pattern with current, total and detail groups).
BUILDING = (
    ("cargo build", re.compile(r"^\s*Building \[[^\]]*\] (?P<current>\d+)/(?P<total>\d+): (?P<detail>.*?)\s*$")),
    ("swift build", re.compile(r"^\[(?P<current>\d+)/(?P<total>\d+)\] (?P<detail>.+)$")),
    (
        "xcodebuild",
        re.compile(r"^(?:CompileSwift|SwiftCompile|CompileC) \S+ \S+ .*?(?P<detail>[^\s/]+\.(?:swift|mm?|c|cpp))\b"),
    ),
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


SHELL_SETUP = re.compile(r"^(?:export|cd|set|source|\.)$|=")


def _shell_label(script: str) -> str:
    """A project's shell command named by its first real step, past `export`/`cd` and variable assignments."""
    for segment in re.split(r"&&|\|\||;|\|", script):
        words = segment.split()
        if words and not SHELL_SETUP.search(words[0]):
            return command_label(words)
    return "command"


def command_label(command: list[str]) -> str:
    """A short name for a check's command: "ruff check", "go vet (agent)", "swift-quality-gate build", "swift test"."""
    if command[:2] == ["sh", "-c"] and len(command) > 4:  # go-quality runs each tool inside its module directory
        return f"{command_label(command[4:])} ({Path(command[3]).name})"
    if len(command) == 3 and Path(command[0]).name in {"sh", "bash", "zsh"} and command[1] == "-c":
        return _shell_label(command[2])
    name = Path(command[0]).name
    rest = command[1:]
    if name.startswith("python") and rest:
        name, rest = (rest[1], rest[2:]) if rest[0] == "-m" and len(rest) > 1 else (Path(rest[0]).stem, rest[1:])
        if "--stage" in rest[:-1]:
            return f"{name} {rest[rest.index('--stage') + 1]}"
        return name
    if name == "node" and rest:
        return Path(rest[0]).stem
    return " ".join([name, *(word for word in rest[:1] if re.fullmatch(r"[a-z][a-z-]*", word))])


def command_step(check: str, index: int, total: int, command: list[str]) -> None:
    """Tells the agent which of a check's commands starts now; the count only when there is more than one."""
    event = {"check": check, "state": "running", "step": command_label(command)}
    emit(event | ({"current": index, "total": total} if total > 1 else {}))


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
    """Counts the finished tests in a command's output, so any project's test run can show "n done (of total)"."""

    __test__ = False  # not a pytest test class

    def __init__(self) -> None:
        self.done, self.total, self.runner = 0, 0, ""

    def feed(self, line: str) -> dict | None:
        announced = ANNOUNCED.match(line)
        if announced:
            self.total += int(announced.group(1))
            return None
        compiled = building(line)
        if compiled:
            return compiled
        for runner, pattern in FINISHED:
            if pattern.match(line):
                self.done, self.runner = self.done + 1, runner
                payload = {"step": runner, "current": self.done}
                if self.total >= self.done:  # a total below the count would be a lie; show the count alone
                    payload["total"] = self.total
                return payload
        return None


class MarkerTail:
    """Relays the markers a running command writes to its output file `fd`; `stop()` after the command ends."""

    def __init__(self, fd: int) -> None:
        self.fd, self.offset, self.pending = fd, 0, b""
        self.counter = TestCounter()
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
            self.pending += chunk
            *lines, self.pending = re.split(rb"[\r\n]", self.pending)  # cargo redraws its bar with \r
            last = None
            for raw in lines:
                text = raw.decode("utf-8", errors="replace")
                payload = parse_marker(text) or self.counter.feed(text)
                last = payload or last
            if last:  # only the newest of a burst: the screen cannot show more than that anyway
                emit(marker_event(CURRENT["check"], last))
            chunk = os.pread(self.fd, 1 << 16, self.offset)
