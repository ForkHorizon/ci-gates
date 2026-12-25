"""Launch the Go CLI for callers still invoking the old Python entry point."""

import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

NEXT = "install Go, then run scripts/install_hooks.py and the same ci-scope command again"


def go_command(gates: Path, *arguments: str) -> list[str]:
    """`ci-scope <arguments>` of this checkout: go builds it once, keeps it in its cache and passes its exit code on.

    The caller's Go settings are put aside: GOFLAGS=-n or a go.work above the checkout would turn a gate into a pass.
    """
    settings = ["GOENV=off", "GOFLAGS=", "GOWORK=off", "GO111MODULE=on", "GOOS=", "GOARCH="]
    # A git hook started by an app has the short system PATH, without Homebrew.
    path = f"{os.environ.get('PATH', os.defpath)}:/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin"
    go = shutil.which("go", path=path) or "go"
    return ["/usr/bin/env", *settings, go, "-C", str(gates), "tool", "ci-scope", *arguments]


def _fail(argv: list[str], detail: str) -> int:
    """Answer as the CLI would: a JSON object with --json, else the first line and a next: line."""
    if any(arg.lstrip("-").split("=")[0] in ("j", "js", "jso", "json") for arg in argv if arg.startswith("-")):
        keys = ("job", "sinceProgressMs", "agentSeenAt", "stallMs")
        payload = {"state": "ERROR", "exitCode": 2, "detail": detail, **dict.fromkeys(keys), "ownerRequests": []}
        print(json.dumps({**payload, "next": NEXT}))
    else:
        print(f"CI Scope: ERROR — {detail}\nnext: {NEXT}")
    return 2


def main(argv: list[str]) -> int:
    root = Path(__file__).resolve().parents[2]
    with tempfile.TemporaryDirectory(prefix="ci-scope-cli-") as directory:
        binary = Path(directory) / "ci-scope"
        try:
            build = subprocess.run(
                ["go", "build", "-trimpath", "-o", str(binary), "./cmd/ci-scope"],
                cwd=root,
                capture_output=True,
                check=False,
            )
            if build.returncode:
                return _fail(argv, "could not build the Go CLI")
            result = subprocess.run([str(binary), *argv], check=False)
            return result.returncode if result.returncode >= 0 else 128 - result.returncode
        except OSError:
            return _fail(argv, "could not start the Go CLI")
        except KeyboardInterrupt:
            return 130
