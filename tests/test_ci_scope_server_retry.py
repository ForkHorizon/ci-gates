"""Tests that server reads are retried while the CI Scope server restarts."""

import io
import json
import unittest
import urllib.error
from unittest import mock

from scripts.ci_agent import ci_scope_server as srv


def reply(body: dict):
    response = mock.MagicMock()
    response.__enter__.return_value.read.return_value = json.dumps(body).encode()
    return response


def status(code: int) -> urllib.error.HTTPError:
    return urllib.error.HTTPError("https://ci.test/x", code, "down", {}, io.BytesIO(b"{}"))


class RestartRetryTests(unittest.TestCase):
    def fetch(self, *outcomes):
        delays: list[float] = []
        with mock.patch("urllib.request.urlopen", side_effect=list(outcomes)) as urlopen:
            try:
                return srv.http_fetch("https://ci.test/x", "token", sleep=delays.append), delays, urlopen.call_count
            except srv.CliError as error:
                return error, delays, urlopen.call_count

    def test_a_timeout_during_a_deploy_is_asked_again(self):
        result, delays, calls = self.fetch(urllib.error.URLError("timed out"), reply({"ok": True}))
        self.assertEqual(result, {"ok": True})
        self.assertEqual((delays, calls), ([2], 2))

    def test_a_proxy_error_while_the_app_restarts_is_asked_again(self):
        result, _, calls = self.fetch(status(502), status(503), reply({"ok": True}))
        self.assertEqual((result, calls), ({"ok": True}, 3))

    def test_a_server_that_stays_down_still_fails_the_gate(self):
        result, delays, calls = self.fetch(*[urllib.error.URLError("refused")] * 3)
        self.assertIsInstance(result, srv.ServerUnavailableError)
        self.assertIn("cannot reach the CI Scope server", str(result))
        self.assertEqual((delays, calls), (list(srv.RETRY_DELAYS), 3))

    def test_a_real_refusal_is_not_retried(self):
        for code in (401, 404, 500):
            result, delays, calls = self.fetch(status(code))
            self.assertIsInstance(result, srv.CliError)
            self.assertEqual((delays, calls), ([], 1))


if __name__ == "__main__":
    unittest.main()
