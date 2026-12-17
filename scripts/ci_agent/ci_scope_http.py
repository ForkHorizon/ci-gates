"""One HTTP call to the CI Scope server that reports every status, for the `ci-scope` command."""

from __future__ import annotations

import http.client
import json
import math
import urllib.error
import urllib.request
from typing import NoReturn

try:
    from ci_agent.ci_scope_server import ServerUnavailableError
except ModuleNotFoundError:
    from .ci_scope_server import ServerUnavailableError


class _RefuseRedirects(urllib.request.HTTPRedirectHandler):
    """A redirect would carry the token header to another URL; return the 3xx to the caller instead."""

    def redirect_request(self, *_args: object, **_kwargs: object) -> None:
        return None


_NO_REDIRECTS = urllib.request.build_opener(_RefuseRedirects)


def http_request(
    url: str, header: str, token: str, body: dict | None = None, timeout: float = 15
) -> tuple[int, dict | None]:
    """Every HTTP status comes back as `(status, json body or None)`; only an unreachable server raises.
    The token travels in `header` and never appears in a message."""
    payload = None if body is None else json.dumps(body).encode("utf-8")
    headers = {header: token, "accept": "application/json"}
    if payload is not None:
        headers["content-type"] = "application/json"
    request = urllib.request.Request(url, data=payload, headers=headers, method="GET" if body is None else "POST")
    try:
        with _NO_REDIRECTS.open(request, timeout=timeout) as response:
            return response.status, _json_or_none(response.read(2_000_000))
    except urllib.error.HTTPError as error:
        try:
            raw = error.read(100_000)
        except (OSError, http.client.HTTPException):  # an error reply cut off mid-body still reports its status
            raw = b""
        finally:
            error.close()
        return error.code, _json_or_none(raw)
    except (OSError, http.client.HTTPException) as error:
        reason = getattr(error, "reason", None) or error.__class__.__name__
        raise ServerUnavailableError(f"cannot reach the CI Scope server ({reason})") from None


def _finite(text: str) -> float:
    number = float(text)
    if not math.isfinite(number):  # 1e999: an int() of it would crash every reader
        raise ValueError(text)
    return number


def _not_a_number(text: str) -> NoReturn:
    raise ValueError(text)  # NaN, Infinity: not JSON, and --json must print valid JSON


def _json_or_none(raw: bytes) -> dict | None:
    try:
        found = json.loads(raw, parse_float=_finite, parse_constant=_not_a_number)
    except (ValueError, RecursionError):  # RecursionError: a hostile, deeply nested body
        return None
    return found if isinstance(found, dict) else None
