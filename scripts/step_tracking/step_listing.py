"""How many tests a typed step will run, asked from its runner before the step runs.

The step's command is cut after the runner's own invocation and that is run with the runner's listing option
(cargo `-- --list`, pytest `--collect-only`, `vitest list`, `go test -list`, `swift test --list-tests`,
`xcodebuild -enumerate-tests`, unittest loaded without running). Only setup (`cd`, `export`, `NAME=value`) may come
before it in the command, so nothing else runs twice. Listing builds what the run builds; the run then reuses it.
"""

from __future__ import annotations

import contextlib
import json
import os
import re
import shlex
import signal
import subprocess
import tempfile
import time
from pathlib import Path

try:
    from step_tracking.check_commands import started
    from step_tracking.ci_scope_activity import ASSIGNMENT, SHELL_SETUP, MarkerTail
except ModuleNotFoundError:
    from .check_commands import started
    from .ci_scope_activity import ASSIGNMENT, SHELL_SETUP, MarkerTail

# The runner's invocation, up to the end of its shell segment. pytest and unittest keep what precedes them in their
# own segment (`python3 -m`, `uv run`), so the same interpreter lists.
INVOCATION = {
    "cargo": re.compile(r"\bcargo\s+(?:\+\S+\s+)?test\b[^&|;\n<>#`()\\]*"),
    "pytest": re.compile(r"(?<![\w./:=-])(?:py\.test|pytest)\b(?![:.-])[^&|;\n<>#`()\\]*"),
    "unittest": re.compile(r"-m\s+unittest\b[^&|;\n<>#`()\\]*"),
    "vitest": re.compile(r"(?<![\w./:=-])vitest(?![\w:.@-])(?:\s+run)?\b[^&|;\n<>#`()\\]*"),
    "go": re.compile(r"\bgo\s+test\b[^&|;\n<>#`()\\]*"),
    "swift": re.compile(r"\bswift\s+test\b[^&|;\n<>#`()\\]*"),
    "xcodebuild": re.compile(r"\bxcodebuild\b[^&|;\n<>#`()\\]*?(?<![\w-])test(?![\w-])[^&|;\n<>#`()\\]*"),
}
SEPARATOR = re.compile(r"&&|\|\||;|\n")
UNSAFE = re.compile(r"[`<>]|\$\(|(?<![&|])[&|](?![&|])")  # a lone & or |, a redirect, a substitution
# Options the listing would not honour: it would list more than the run runs (or print JSON).
FILTERS = {
    "go": re.compile(r"^--?(?:test\.)?(?:run|skip|json)(?:=|$)"),
    "swift": re.compile(r"^--(?:filter|skip)(?:=|$)"),
    # a clean would make the run build it all again; a result bundle left by the listing would make the run refuse
    "xcodebuild": re.compile(r"^(?:-(?:only|skip)-testing|clean$|-resultBundlePath$)"),
}
# What may follow the runner's invocation: closing subshells, then the end or the next command (dropped).
AFTER = re.compile(r"[ \t]*((?:\)[ \t]*)*)(?:$|&&|\|\||;|\n)")
TIMEOUT_SECONDS = 600  # cargo, swift and xcodebuild build the tests first; past this the remembered count will do
# What may launch the runner in its own command: `uv run pytest`, `python3 -m unittest`, `npx vitest`, `env A=1 cargo`.
LAUNCHERS = {"env", "exec", "time", "nice", "uv", "uvx", "poetry", "pipenv", "hatch", "rye", "npx", "pnpm"}
LAUNCHERS |= {"yarn", "npm", "bun", "bunx", "xcrun"}
PYTHON_TOOLS = {"uv", "poetry", "pipenv", "hatch", "rye"}
RECURSIVE = {"-r", "--recursive", "--workspaces", "-ws"}  # one run per package would write one listing file
SCRIPT_FIRST = {"npm", "pnpm", "yarn", "bun"}  # `pnpm vitest` runs a package.json script so named before the binary
PYTHON = re.compile(r"^(?:\S*/)?python[\d.]*$")
MAX_OUTPUT_BYTES = 32 * 1024 * 1024
WATCH_SECONDS = 0.1


def _setup_only(prefix: str) -> bool:
    """Whether the complete shell segments of `prefix` only set the scene: run twice, they do no harm. Nothing may run
    in the background, through a pipe, a redirect or a command substitution."""
    if UNSAFE.search(prefix) or prefix.count("'") % 2 or prefix.count('"') % 2:  # inside quotes: someone's argument
        return False
    *segments, own = SEPARATOR.split(prefix)  # `own`: the start of the runner's own command
    for segment in segments:
        words = _command_words(segment)
        if words and words[0] not in SHELL_SETUP:
            return False
    return _launched(_command_words(own))


def _launched(words: list[str]) -> bool:
    """Whether the words before the runner in its own command only launch it: a launcher, its options with their
    values, `exec`/`dlx`, `run` after a Python tool (`npm run vitest` would run a script named so), `env` settings."""
    if not words:
        return True
    first, previous = words[0], words[0]
    if first not in LAUNCHERS and not PYTHON.match(first):
        return False
    verbs = {"exec", "dlx", "x"} | ({"run"} if first in PYTHON_TOOLS else set())
    if (first in SCRIPT_FIRST and not verbs & set(words)) or RECURSIVE & set(words):
        return False
    for word in words[1:]:
        value = previous.startswith("-") and "=" not in previous and previous not in {"-m", "-c"}
        setting = first == "env" and ASSIGNMENT.match(word)
        if not (word.startswith("-") or word in verbs or value or setting):
            return False
        previous = word
    return True


def _command_words(segment: str) -> list[str]:
    words = segment.replace("(", " ").replace('"', "").replace("'", "").split()
    while words and ASSIGNMENT.match(words[0]):
        words = words[1:]
    return words


def _listable(runner: str, command: str, found: re.Match) -> bool:
    """Only setup before the runner, no filter its listing ignores, and the runner does not run again later (a listing
    of its first run would not be the step's total)."""
    filtered = runner in FILTERS and any(map(FILTERS[runner].match, found.group().split()))
    return (
        _setup_only(command[: found.start()]) and not filtered and not INVOCATION[runner].search(command, found.end())
    )


def whole_step(runner: str, command: str) -> bool:
    """Whether `command` is the runner alone (after setup): what it announces is the whole step's total."""
    found = INVOCATION[runner].search(command)
    return bool(found and _listable(runner, command, found)) and not command[found.end() :].strip(" \t\n)")


def listing_script(runner: str, command: str, output: Path) -> str | None:
    """The script that lists the tests of a step's `command` (writing to `output` where the runner needs a file), or
    None when the runner cannot tell or something other than setup would run before it."""
    found = INVOCATION[runner].search(command) if runner in INVOCATION else None
    closers = AFTER.match(command, found.end()) if found else None  # a redirect, pipe or comment bends a listing
    if not found or not closers or not _listable(runner, command, found):
        return None
    head, invocation, path = command[: found.start()], found.group().rstrip(), shlex.quote(str(output))
    if runner == "cargo":
        return head + invocation + (" --list" if "--" in invocation.split() else " -- --list") + closers[1]
    if runner == "unittest":
        return head + re.sub(r"-m\s+unittest", "-m ci_scope_unittest_list", invocation, count=1) + closers[1]
    if runner == "vitest":
        listed = re.sub(r"vitest(?:\s+run)?", f"vitest list --json={path}", invocation, count=1)
        return head + listed + closers[1]
    extra = {
        "pytest": " --collect-only",
        "go": " -list .",
        "swift": " --list-tests",
        "xcodebuild": f" -enumerate-tests -test-enumeration-style flat -test-enumeration-format json"
        f" -test-enumeration-output-path {path}",
    }
    return head + invocation + extra[runner] + closers[1]


LISTED = {
    "cargo": re.compile(r"^(\d+) tests?, (\d+) benchmarks?$", re.MULTILINE),
    "go": re.compile(r"^(?:Test|Fuzz|Example)\w*$", re.MULTILINE),  # top-level tests; benchmarks do not run
    "swift": re.compile(r"^[A-Za-z_]\w*\.\S.*$", re.MULTILINE),  # Module.Class/test, Module.Suite/`raw name`()
    "unittest": re.compile(r"^(\d+) tests? listed$", re.MULTILINE),
}
PYTEST_COLLECTED = re.compile(r"(?:^|[= ])(\d+)(?:/\d+)? tests? collected|(?:^|[= ])no tests collected", re.MULTILINE)
# go -list prints names, package lines, module downloads; benchmarks are listed but do not run
GO_OTHER = re.compile(r"^(?:(?:ok|\?|go:)\s|\s+(?:\S+\s+)?coverage:|(?:Test|Fuzz|Example|Benchmark)\w*$)")
PYTEST_FILE = re.compile(r"^\S+\.py: (\d+)$", re.MULTILINE)  # what -qq prints: one count per file


def _from_file(runner: str, output: Path) -> int | None:
    data = json.loads(output.read_text(encoding="utf-8"))
    if runner == "vitest":  # vitest leaves skipped tests out of its list
        return len(data) if isinstance(data, list) else None
    return sum(len(value["enabledTests"]) for value in data["values"])


def parse_listing(runner: str, text: str, output: Path) -> int | None:
    """The number of tests a listing reports, or None when it does not say."""
    if runner in {"vitest", "xcodebuild"}:
        try:
            return _from_file(runner, output)
        except (OSError, ValueError, KeyError, TypeError):
            return None
    if runner == "pytest":
        found = [int(number or 0) for number in PYTEST_COLLECTED.findall(text)]
        files = [int(number) for number in PYTEST_FILE.findall(text)]
        return found[-1] if found else sum(files) if files else None
    matches = LISTED[runner].findall(text)
    if runner == "cargo":
        return sum(int(tests) + int(benches) for tests, benches in matches) if matches else None
    if runner == "unittest":
        return int(matches[-1]) if matches else None
    return _go_count(text, matches) if runner == "go" else len(matches)


def _go_count(text: str, names: list[str]) -> int | None:
    """Not `go test -list` output (JSON, a build error with exit 0) is no count rather than 0."""
    return None if any(line.strip() and not GO_OTHER.match(line) for line in text.split("\n")) else len(names)


def _wait(process: subprocess.Popen, *sinks: int) -> int | None:
    """The listing's exit code, or None after killing it for running too long or writing too much. Whatever it left
    running in the background is killed too, while the listing is not yet reaped (its group id cannot be reused)."""
    deadline, finished = time.monotonic() + TIMEOUT_SECONDS, False
    while not finished and time.monotonic() <= deadline and _written(sinks) <= MAX_OUTPUT_BYTES:
        finished = _exited(process)
        if not finished:
            time.sleep(WATCH_SECONDS)
    with contextlib.suppress(OSError):
        os.killpg(process.pid, signal.SIGKILL)
    code = process.wait()
    return code if finished else None


def _written(sinks: tuple[int, ...]) -> int:
    return sum(os.fstat(sink).st_size for sink in sinks)


def _exited(process: subprocess.Popen) -> bool:
    """Whether the process has exited, without reaping it."""
    if hasattr(os, "waitid"):
        return os.waitid(os.P_PID, process.pid, os.WEXITED | os.WNOHANG | os.WNOWAIT) is not None
    # ponytail: Python before 3.13 on macOS has no waitid; reaping first leaves a tiny window in which the group id
    # could be handed to a new session (macOS hands out pids in order, so practically never).
    return process.poll() is not None


def listed_count(runner: str, command: str, cwd: Path, env: dict[str, str], counter=None) -> int | None:
    """How many tests the step will run, while the CI Scope agent listens (listing costs time nobody else sees);
    None when the runner cannot tell or the listing fails. Its build progress is relayed through `counter`."""
    if os.environ.get("CI_SCOPE_ACTIVITY") != "1":
        return None
    # the listing is read from stdout; stderr (build progress, warnings) is only relayed
    with tempfile.TemporaryDirectory(prefix="ci-scope-list-") as folder, tempfile.TemporaryFile() as sink:
        output = Path(folder) / "tests.json"
        script = listing_script(runner, command, output)
        if script is None:
            return None
        if runner == "unittest":
            here = str(Path(__file__).resolve().parents[1])
            env = {**env, "PYTHONPATH": os.pathsep.join(filter(None, [here, env.get("PYTHONPATH")]))}
        with tempfile.TemporaryFile() as listing, MarkerTail(sink.fileno(), counter=counter):
            try:
                with started(["/bin/sh", "-c", script], cwd=cwd, env=env, stdout=listing, stderr=sink) as process:
                    code = _wait(process, sink.fileno(), listing.fileno())
            except OSError:
                return None
            listing.seek(0)
            text = listing.read(MAX_OUTPUT_BYTES).decode("utf-8", errors="replace")
        listed = parse_listing(runner, text, output)
    # pytest exits 5 when it collects nothing: a step with no tests, not a failed listing
    return listed if code == 0 or (runner == "pytest" and code == 5 and listed == 0) else None
