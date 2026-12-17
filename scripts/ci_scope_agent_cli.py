#!/usr/bin/env python3
"""`ci-scope`: tell an AI agent what the CI Scope check of a commit is doing and what to do next.

Reads the CI Scope server only. It never calls GitHub or `gh` (owner rule: polling GitHub once burned the API quota).
"""

from __future__ import annotations

import argparse
import re
import sys
import time
import urllib.parse
from collections.abc import Callable
from pathlib import Path
from typing import NoReturn

try:
    from ci_agent.ci_scope_agent_format import one_line, render, render_json
    from ci_agent.ci_scope_agent_state import FINAL_STATES, Verdict, classify
    from ci_agent.ci_scope_agent_target import Target, is_pushed, marker_name, resolve_target, write_marker
    from ci_agent.ci_scope_errors import CliError
    from ci_agent.ci_scope_server import (
        TOKEN_HEADER,
        Server,
        ServerUnavailableError,
        agent_settings,
        fetch_request_status,
    )
    from ci_agent.ci_scope_http import http_request as default_request
except ModuleNotFoundError:
    from .ci_agent.ci_scope_agent_format import one_line, render, render_json
    from .ci_agent.ci_scope_agent_state import FINAL_STATES, Verdict, classify
    from .ci_agent.ci_scope_agent_target import Target, is_pushed, marker_name, resolve_target, write_marker
    from .ci_agent.ci_scope_errors import CliError
    from .ci_agent.ci_scope_server import (
        TOKEN_HEADER,
        Server,
        ServerUnavailableError,
        agent_settings,
        fetch_request_status,
    )
    from .ci_agent.ci_scope_http import http_request as default_request

# A string, so the module still imports on the Mac's /usr/bin/python3 (3.9), which wrappers may pick up.
Request = Callable[..., "tuple[int, dict | None]"]


def common_flags(parser: argparse.ArgumentParser) -> None:
    parser.add_argument("--root", help="The local checkout of the repository (default: the current directory).")
    parser.add_argument("--repository", help="owner/name (default: the origin remote of the root).")
    parser.add_argument("--head", help="Full commit sha (default: HEAD of the root).")
    parser.add_argument("--json", action="store_true", help="Print one JSON object and nothing else.")


class Parser(argparse.ArgumentParser):
    """A usage error is an ERROR line (exit 2) like any other, so an agent with --json still gets one object."""

    def error(self, message: str) -> NoReturn:
        raise CliError(f"{message} (see {self.prog} --help)")


def parse_args(argv: list[str]) -> argparse.Namespace:
    parser = Parser(prog="ci-scope", description="What the CI Scope check of a commit is doing.")
    commands = parser.add_subparsers(dest="command", required=True)
    common_flags(commands.add_parser("status", help="Print the state of the check once."))
    return parser.parse_args(argv)


def server_reader(request: Request) -> Callable[[str, str], dict]:
    """A fetch for the shared helpers that reports any status but 200 as a server error, never as 'no job'."""

    def fetch(url: str, token: str) -> dict:
        status, body = request(url, TOKEN_HEADER, token)
        path = urllib.parse.urlsplit(url).path
        if status == 401:
            raise CliError("the server refused this device's read token (401): tell the owner")
        if 400 <= status < 500 and status != 429:  # refused again on retry: waiting does not help
            said = one_line((body or {}).get("error"), 80) or "no reason given"
            raise CliError(f"the server refused {path} ({status}, {said}): tell the owner")
        if status != 200 or body is None:
            raise ServerUnavailableError(f"the server answered {status} for {path}")
        return body

    return fetch


def status(target: Target, server: Server, now: int) -> tuple[Verdict, dict]:
    query = urllib.parse.urlencode({"repository": target.repository, "head": target.head}, safe="/")
    reply = server.fetch(f"{server.base_url}/api/ci/v2/local-gates/jobs?{query}", server.token)

    def load(job: dict) -> list[dict]:
        # The route compares the repository case-sensitively: send the job's own spelling, not the origin slug.
        return fetch_request_status(server, str(job["repository"]), str(job["headSha"]))

    return classify(reply, (target.repository, target.head), now, load, is_pushed(target)), reply


def show(verdict: Verdict, target: Target | None, reply: dict, options: tuple[bool, int, Path]) -> int:
    as_json, now, home = options
    text = render_json(verdict, target, reply, (now, home)) if as_json else render(verdict, target, now, home)
    print(text)
    mark_shown(verdict, home)
    return verdict.exit_code


def mark_shown(verdict: Verdict, home: Path) -> None:
    """The marker the hooks read: final states and a named owner request only, and only for a well-formed job."""
    job = verdict.job or {}
    shown = verdict.state in FINAL_STATES or (verdict.state == "NEEDS-OWNER" and verdict.request_id is not None)
    if not (shown and isinstance(job.get("id"), str) and isinstance(job.get("updatedAt"), int)):
        return
    try:
        write_marker(home, marker_name(job["id"], job["updatedAt"], 0, verdict.state))
    except (OSError, ValueError) as error:  # ValueError: an id that cannot be a file name; the verdict stands
        print(f"ci-scope: could not write the shown marker ({type(error).__name__})", file=sys.stderr)


def settings() -> tuple[str, str, str]:
    """A device that is not set up is a setup error for the owner, not a server that will come back."""
    try:
        url, token, agent = agent_settings()
        parts = urllib.parse.urlsplit(url)
        _port = parts.port  # ValueError on a malformed port
        if not parts.hostname or not re.fullmatch(r"[!-~]+", token):
            raise CliError("malformed URL or read token")
        return url, token, agent
    except ServerUnavailableError as error:
        raise CliError(f"{error}: tell the owner") from None
    except (CliError, AttributeError, TypeError, ValueError, OSError) as error:
        cause = str(error) if isinstance(error, CliError) else f"unreadable ({type(error).__name__})"
        raise CliError(
            f"CI Scope settings (~/.config/ci-scope/device.json or CI_SCOPE_URL): {cause}: tell the owner"
        ) from None


def main(argv: list[str], request: Request = default_request, clock: Callable[[], float] = time.time) -> int:
    for stream in (sys.stdout, sys.stderr):  # a terminal without UTF-8 still gets the verdict (— becomes \u2014)
        if hasattr(stream, "reconfigure"):
            stream.reconfigure(errors="backslashreplace")
    home, now = Path.home(), int(clock() * 1000)
    try:
        args = parse_args(argv)
    except CliError as error:
        return show(Verdict("ERROR", str(error)), None, {}, ("--json" in argv, now, home))
    target: Target | None = None
    try:
        try:
            target = resolve_target(args)
        except CliError:
            raise
        except (OSError, RuntimeError, ValueError) as error:  # git missing, a bad --root, an undecodable path
            raise CliError(f"cannot read the checkout ({type(error).__name__}): check --root and git") from None
        url, token, _agent = settings()
        verdict, reply = status(target, Server(url, token, server_reader(request)), now)
        # Rendering reads the reply too, so a malformed one is reported here as ERROR, never as a traceback.
        return show(verdict, target, reply, (args.json, now, home))
    except CliError as error:
        reason = "server" if isinstance(error, ServerUnavailableError) else ""
        return show(Verdict("ERROR", str(error), reason=reason), target, {}, (args.json, now, home))
    except (ArithmeticError, AttributeError, KeyError, RecursionError, TypeError, ValueError, OSError) as error:
        # Setup errors are CliErrors by now, so this is a reply the command cannot read: the server's to fix.
        message = f"the CI Scope server sent a reply this command cannot read ({type(error).__name__})"
        return show(Verdict("ERROR", message, reason="server"), target, {}, (args.json, now, home))


if __name__ == "__main__":
    # The ci-scope command is the Go CLI; a direct legacy invocation builds and runs it.
    try:
        from ci_agent.ci_scope_go_cli import main as go_main
    except ModuleNotFoundError:
        from .ci_agent.ci_scope_go_cli import main as go_main

    sys.exit(go_main(sys.argv[1:]))
