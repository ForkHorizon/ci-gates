"""PreToolUse guard: refuse agent edits to existing (tracked) test files. The guard itself is `ci-scope gate test-guard`."""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path

try:
    from ci_agent.ci_scope_go_cli import go_command
except ModuleNotFoundError:
    from .ci_agent.ci_scope_go_cli import go_command

OVERRIDE = "CI_SCOPE_ALLOW_TEST_EDIT"


def main(stdin_text: str, cwd: Path) -> int:
    if os.environ.get(OVERRIDE) == "1":
        return 0
    command = go_command(Path(__file__).resolve().parents[1], "gate", "test-guard", str(cwd))
    try:
        code = subprocess.run(command, input=stdin_text, text=True, check=False).returncode
    except OSError as error:
        print(f"test guard skipped: {error}", file=sys.stderr)
        return 0
    return 2 if code == 3 else 0  # 3 is the guard's refusal; a go that could not run it never blocks an edit


if __name__ == "__main__":
    raise SystemExit(main(sys.stdin.read(), Path.cwd()))
