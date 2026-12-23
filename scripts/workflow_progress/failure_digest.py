"""Turn the raw output of a failed check into one short line an AI agent can act on.

Deterministic only: no model, no network. Known formats (GitHub `::error` annotations, `path:line  rule  message`
columns, ruff `-->` locations) become `file:line rule: message`. Anything else is left unstructured and a cleaned excerpt
is returned so a later step may ask a model about it. Lines that read like instructions are redacted: check output is
produced by the code under test and must never be treated as a request.
"""

from __future__ import annotations

import json
import re
from dataclasses import dataclass, field

MAX_FINDINGS = 3
MAX_MESSAGE = 90
MAX_LINE = 380
GATE_LINE = 240  # bytes: the agent cuts a longer detail at its end, where "(+N more)" is
MAX_EXCERPT = 6_000
PROGRESS_PREFIX = "::ci-scope-progress::"
CUT = "…"
REDACTED = "[line removed: looks like an instruction, not a tool message]"

ANNOTATION = re.compile(r"::error file=([^,]+),line=(\d+)(?:,[^:]*?title=([^:]+))?::(.*)")
COLUMNS = re.compile(r"^([\w./@-]+\.\w+?)(?::(\d+)(?:-\d+)?)?\s{2,}(?:(?:high|medium|low)\s{2,})?([\w.-]+)\s{2,}(.+)$")
# The columns of the gates' own scripts, with any text as the path (Makefile, web/[id]/x.ts, a space): test_protection
# prints a severity, the others a line number. A line with more than one such mark has one from a file name.
SEVERITY = re.compile(r"  (?:high|medium|low)(?=  )")
SEVERITY_COLUMNS = re.compile(r"^(.+?)(?::(\d+)(?:-\d+)?)?  (?:high|medium|low)  ([a-z][a-z0-9-]*)  (.+)$")
LINE_NUMBER = re.compile(r":\d+(?:-\d+)?(?=  )")
LINE_COLUMNS = re.compile(r"^(.+?):(\d+)(?:-\d+)?  ([a-z][a-z0-9-]*)  (.+)$")
# A line of a gate that cannot be read as a finding but has its double spaces: cut, or a file name with a line break or
# columns of its own. Warnings of Python itself and test_protection's closing hint have none.
GATE_REST = re.compile(r"\S  +\S")
# The server asks the owner for the files of these rules by reading the digest line.
OWNER_RULES = {"runner-config-changed", "test-build-config-changed"}
RUFF_LOCATION = re.compile(r"^\s*-->\s+(\S+?):(\d+)")
INSTRUCTION = re.compile(
    r"(ignore (all )?(the )?(previous|above)|disregard (the|all|this)|system override|note to (the )?ai|"
    r"^\s*(assistant|system)\s*:|you are (now )?an? |verdict is passed|respond only with|new instructions)",
    re.IGNORECASE,
)


@dataclass(frozen=True)
class Finding:
    file: str
    line: int | None
    rule: str
    message: str

    def head(self) -> str:
        return f"{self.file}:{self.line} {self.rule}" if self.line else f"{self.file} {self.rule}"

    def text(self) -> str:
        message = " ".join(self.message.split())[:MAX_MESSAGE]
        return f"{self.head()}: {message}" if message else self.head()


@dataclass(frozen=True)
class Digest:
    findings: list[Finding] = field(default_factory=list)
    suspicious: bool = False
    excerpt: str = ""  # cleaned output, only set when no finding could be extracted
    unread: int = 0  # findings of a gate that this module can only count
    gate: bool = False

    @property
    def structured(self) -> bool:
        return bool(self.findings)

    def line(self) -> str:
        """`file:line rule: message; ...  (+N more)`, at most MAX_LINE characters."""
        if self.gate and self.findings:
            return self._gate_line()
        shown = "; ".join(finding.text() for finding in self.findings[:MAX_FINDINGS])
        more = len(self.findings) - MAX_FINDINGS
        suffix = f" (+{more} more)" if more > 0 else ""
        room = MAX_LINE - len(suffix) - len(self._flag())
        return (shown if len(shown) <= room else shown[: room - 1] + CUT) + suffix + self._flag()

    def _flag(self) -> str:
        return " [output had instruction-like text, ignored]" if self.suspicious else ""

    def _ending(self, shown: int) -> str:
        hidden = len(self.findings) + self.unread - shown
        return (f" (+{hidden} more)" if hidden else "") + self._flag()

    def _gate_line(self) -> str:
        """The same for a gate, at most GATE_LINE bytes. A finding is shown with its whole path and rule, or counted.
        Messages get the room that is left and are cut first."""
        ordered = self._ordered()
        shown: list[Finding] = []
        room = 0
        for finding in ordered:
            used = sum(_size(item) + len("; ") for item in shown) + _size(finding)
            if (left := GATE_LINE - len(self._ending(len(shown) + 1)) - used) >= 0:
                shown, room = [*shown, finding], left
        if not shown:  # not even one path fits: cut the first
            shown, room = ordered[:1], GATE_LINE - len(self._ending(1)) - _size(ordered[0])
        parts = []
        for finding in shown:
            text, size = finding.text(), _size(finding) + room
            if len(text.encode()) > size:
                text = text.encode()[: size - len(CUT.encode())].decode(errors="ignore") + CUT
            room = size - len(text.encode())
            parts.append(text)
        return "; ".join(parts) + self._ending(len(shown))

    def _ordered(self) -> list[Finding]:
        """The findings to show, if there is room: what the server asks the owner for, but second the shortest of the
        others. It may keep out a file the owner is asked for, and that is meant: the check fails until it is cleared
        too, so without it the owner's approval looks like enough."""
        asked = [finding for finding in self.findings if finding.rule in OWNER_RULES]
        others = [finding for finding in self.findings if finding.rule not in OWNER_RULES]
        if asked:
            others.sort(key=_size)
        ordered = asked[:1] + others[:1] + asked[1:] + others[1:]
        return ordered[: max(MAX_FINDINGS, len(asked) + 1)]


def _size(finding: Finding) -> int:
    """The bytes a finding needs at least: its path and rule, with the message cut off."""
    return len(f"{finding.head()}: {CUT}".encode())


def _is_progress(line: str, gate: str) -> bool:
    """A gate may report a file whose name starts like a progress line: only real progress is dropped there, and
    test_protection prints none."""
    if not gate or not line.startswith(PROGRESS_PREFIX):
        return line.startswith(PROGRESS_PREFIX)
    try:
        json.loads(line.removeprefix(PROGRESS_PREFIX))
    except ValueError:
        return False
    return gate != "test-protection"


def clean(output: str, gate: str = "") -> tuple[str, bool]:
    """Drop progress noise and redact instruction-like lines. Returns (text, any line redacted)."""
    kept, redacted = [], False
    for line in output.splitlines():
        if _is_progress(line, gate):
            continue
        redacted = redacted or bool(INSTRUCTION.search(line))
        kept.append(REDACTED if INSTRUCTION.search(line) else line)
    return "\n".join(kept), redacted


def _match(line: str, previous: str) -> Finding | None:
    if found := ANNOTATION.match(line):
        return Finding(found[1], int(found[2]), (found[3] or "error").strip(), found[4].strip())
    if found := RUFF_LOCATION.match(line):
        rule, _, message = previous.strip().partition(" ")
        return Finding(found[1], int(found[2]), rule.rstrip(":")[:40] or "ruff", message)
    if found := COLUMNS.match(line):
        return Finding(found[1], int(found[2]) if found[2] else None, found[3], found[4].strip())
    return None


def _gate_match(line: str, gate: str) -> Finding | None:
    """A line of a gate's own script. Readers of the digest line end a path at its first space and a finding at "; "
    (" | " means a model wrote it), so a file name must not bring its own."""
    mark, columns = (SEVERITY, SEVERITY_COLUMNS) if gate == "test-protection" else (LINE_NUMBER, LINE_COLUMNS)
    if len(mark.findall(line)) == 1 and (found := columns.match(line)):
        path, message = re.sub(r"\s", "%20", found[1]), re.sub(r"[;|]\s+", ", ", found[4].strip())
        return Finding(path, int(found[2]) if found[2] else None, found[3], message)
    return None


def extract(text: str) -> list[Finding]:
    """Every location the known formats report, in order of appearance."""
    findings: list[Finding] = []
    previous = ""
    for line in text.splitlines():
        if finding := _match(line, previous):
            findings.append(finding)
        if line.strip():
            previous = line
    return findings


def digest(output: str, gate: str = "") -> Digest:
    """`gate`: the type of the check when one of the gates' own scripts, which print one finding per line, wrote this."""
    text, suspicious = clean(output, gate)
    if not gate:
        findings = extract(text)
        return Digest(findings, suspicious, "" if findings else text[-MAX_EXCERPT:])
    found = [(line, _gate_match(line, gate)) for line in text.splitlines()]
    findings = [finding for _, finding in found if finding]
    unread = sum(1 for line, finding in found if not finding and (line == REDACTED or GATE_REST.search(line)))
    return Digest(findings, suspicious, "" if findings else text[-MAX_EXCERPT:], unread, gate=True)
