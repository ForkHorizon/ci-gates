"""Reading the project config and protected-file baseline from the CI Scope server (read only)."""

from __future__ import annotations

import hashlib
import json
import os
import time
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

try:
    from ci_agent.ci_scope_errors import CliError, NotRegisteredError
except ModuleNotFoundError:
    from .ci_scope_errors import CliError, NotRegisteredError

TOKEN_HEADER = "x-ci-scope-config-token"
Fetch = Callable[[str, str], dict]
Post = Callable[[str, str, dict], dict]


class ServerUnavailableError(CliError):
    """The server could not be reached or answered with an error."""


def _restarting(message: str) -> ServerUnavailableError:
    """Unreachable, or its proxy says the app behind it is down: usually a deploy, worth asking again."""
    error = ServerUnavailableError(message)
    error.restarting = True
    return error


# ponytail: about 7 s of retries covers a server restart; a longer outage still fails the gate.
RETRY_DELAYS = (2, 5)
RESTART_STATUSES = {502, 503, 504}


def http_post(url: str, token: str, body: dict) -> dict:
    payload = json.dumps(body).encode("utf-8")
    headers = {TOKEN_HEADER: token, "accept": "application/json", "content-type": "application/json"}
    request = urllib.request.Request(url, data=payload, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(request, timeout=15) as response:
            return json.loads(response.read(2_000_000))
    except urllib.error.HTTPError as error:
        raise ServerUnavailableError(f"the server refused the request ({error.code})") from error
    except OSError as error:
        raise ServerUnavailableError(f"cannot reach the CI Scope server: {error}") from error


@dataclass(frozen=True)
class Server:
    base_url: str
    token: str
    fetch: Fetch
    post: Post = http_post


def canonical_config(config: dict) -> str:
    """Same text as the server's canonicalConfig: sorted keys, compact, trailing newline."""
    return json.dumps(config, sort_keys=True, separators=(",", ":"), ensure_ascii=False) + "\n"


def _device_file(path: Path) -> dict:
    if path.stat().st_mode & 0o077:
        raise CliError(f"{path} must not be readable by other users (chmod 600)")
    return json.loads(path.read_text(encoding="utf-8"))


def device_settings(environ: dict[str, str] | None = None, home: Path | None = None) -> tuple[str, str]:
    env = os.environ if environ is None else environ
    url, token = env.get("CI_SCOPE_URL", ""), env.get("CI_SCOPE_CONFIG_TOKEN", "")
    if not (url and token):
        path = (home or Path.home()) / ".config/ci-scope/device.json"
        if not path.is_file():
            raise ServerUnavailableError(f"this device is not set up: missing {path}")
        data = _device_file(path)
        url, token = str(data.get("url", "")), str(data.get("token", ""))
    if not url.startswith("https://") and not url.startswith("http://localhost"):
        raise CliError("the CI Scope server URL must use https")
    return url.rstrip("/"), token


def agent_settings(environ: dict[str, str] | None = None, home: Path | None = None) -> tuple[str, str, str]:
    """`device_settings` plus the agent token ("" when this device has none: read commands still work)."""
    env = os.environ if environ is None else environ
    url, token = device_settings(env, home)
    agent = env.get("CI_SCOPE_AGENT_TOKEN", "")
    path = (home or Path.home()) / ".config/ci-scope/device.json"
    if not agent and path.is_file():
        try:
            agent = str(_device_file(path).get("agentToken", "") or "")
        except (CliError, AttributeError, OSError, ValueError):
            # Reachable only when the URL and read token came from the environment (device_settings already read a
            # bad file otherwise): read commands go on, and the token of an unsafe file is never used.
            agent = ""
    return url, token, agent


def require_agent_token(agent_token: str) -> str:
    if not agent_token:
        raise CliError("this device has no agent token (agentToken in ~/.config/ci-scope/device.json)")
    return agent_token


def _not_found_message(error: urllib.error.HTTPError) -> str:
    """The server answers 404 for two different reasons; say which one, so a registered project is not called unregistered."""
    try:
        code = json.loads(error.read(10_000)).get("error")
    except (OSError, ValueError, AttributeError):
        code = None
    if code == "baseline_not_found":
        return (
            "this repository is registered with CI Scope but has no protected-files baseline yet: "
            "the owner saves one on the website (Projects, then the repository)"
        )
    return "this repository is not registered with CI Scope"


def http_fetch(url: str, token: str, sleep: Callable[[float], None] = time.sleep) -> dict:
    """A read is safe to repeat, so one that hits a restarting server is asked again before the gate fails."""
    for delay in RETRY_DELAYS:
        try:
            return _fetch_once(url, token)
        except ServerUnavailableError as error:
            if not getattr(error, "restarting", False):
                raise
            sleep(delay)
    return _fetch_once(url, token)


def _fetch_once(url: str, token: str) -> dict:
    request = urllib.request.Request(url, headers={TOKEN_HEADER: token, "accept": "application/json"})
    try:
        with urllib.request.urlopen(request, timeout=15) as response:
            return json.loads(response.read(2_000_000))
    except urllib.error.HTTPError as error:
        if error.code == 404:
            raise NotRegisteredError(_not_found_message(error)) from error
        failure = _restarting if error.code in RESTART_STATUSES else ServerUnavailableError
        raise failure(f"the server refused the request ({error.code})") from error
    except OSError as error:
        raise _restarting(f"cannot reach the CI Scope server: {error}") from error


def fetch_project(server: Server, repository: str, version: int | None = None) -> tuple[dict, dict[str, str]]:
    """The config (a pinned past version when `version` is given) and the protected-file baseline."""
    config, baseline, _approved = fetch_project_with_approvals(server, repository, version)
    return config, baseline


def fetch_project_with_approvals(
    server: Server, repository: str, version: int | None = None
) -> tuple[dict, dict[str, str], dict[str, set[str | None]]]:
    """Like `fetch_project`, plus the content the owner approved for pull requests that are not merged yet."""
    quoted = urllib.parse.quote(repository, safe="/")
    pinned = f"&version={version}" if version else ""
    config_reply = server.fetch(
        f"{server.base_url}/api/ci/v2/projects/config?repository={quoted}{pinned}", server.token
    )
    config = config_reply["config"]
    if hashlib.sha256(canonical_config(config).encode("utf-8")).hexdigest() != config_reply.get("digest"):
        raise CliError("the config digest does not match; refusing to use it")
    baseline_reply = server.fetch(f"{server.base_url}/api/ci/v2/projects/baseline?repository={quoted}", server.token)
    baseline = {item["path"]: item["fingerprint"] for item in baseline_reply["baseline"]["files"]}
    approved: dict[str, set[str | None]] = {}
    for item in baseline_reply.get("approved", []):
        approved.setdefault(item["path"], set()).add(item["fingerprint"])
    return config, baseline, approved


def fetch_approved_tests(server: Server, repository: str) -> list[dict]:
    """Edits to existing tests the owner approved (`path`, `fingerprint`); none when the server cannot say."""
    quoted = urllib.parse.quote(repository, safe="/")
    try:
        reply = server.fetch(f"{server.base_url}/api/ci/v2/changes/test-approved?repository={quoted}", server.token)
        return [{"path": item["path"], "fingerprint": item["fingerprint"]} for item in reply["approved"]]
    except (CliError, KeyError, TypeError):
        return []


def fetch_request_status(server: Server, repository: str, head: str = "") -> list[dict]:
    """What happened to the owner requests of a repository (newest first); the read token cannot decide any."""
    query = urllib.parse.urlencode({"repository": repository, **({"head": head} if head else {})}, safe="/")
    return list(server.fetch(f"{server.base_url}/api/ci/v2/changes/status?{query}", server.token)["requests"])


def open_test_request(server: Server, repository: str, items: list[dict], reason: str) -> int:
    """Ask the owner to approve edits to existing tests; returns the request id."""
    reply = server.post(
        f"{server.base_url}/api/ci/v2/changes/test-request",
        server.token,
        {"repository": repository, "items": items, "reason": reason},
    )
    return int(reply["id"])
