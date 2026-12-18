"""ci-scope status error paths: server errors, malformed replies, usage errors, and their next: lines."""

import contextlib
import io
import json
import os
import socket
from unittest import mock

from scripts import ci_scope_agent_cli as cli
from scripts.ci_agent.ci_scope_http import http_request as default_request
from tests.agent.test_ci_scope_agent_cli import AGENT, TOKEN, StatusFixture


class StatusErrorTests(StatusFixture):
    def test_error_next_line_waits_for_the_server_and_sends_setup_errors_to_the_owner(self):
        unavailable = {"unavailable": True, "total": 0, "queued": 0, "active": 0, "recent": []}
        for status, body, words in (
            (200, unavailable, "did not answer; wait a minute"),
            (503, None, "did not answer; wait a minute"),
            (401, {"error": "x"}, "fix the error above"),
            (404, None, "fix the error above"),
            (302, {"total": 0, "queued": 0, "active": 0, "recent": []}, "did not answer; wait a minute"),
        ):
            with self.subTest(status=status):
                code, out = self.run_cli(request=lambda *_a, s=status, b=body, **_k: (s, b))
                self.assertEqual(code, 2)
                self.assertIn(words, out.splitlines()[-1])
        with mock.patch.dict(os.environ, {"CI_SCOPE_URL": "", "CI_SCOPE_CONFIG_TOKEN": ""}):
            code, out = self.run_cli()
        self.assertEqual(code, 2)
        self.assertIn("this device is not set up", out)
        self.assertIn("next: fix the error above", out)

    def test_malformed_replies_are_errors_and_json_stays_one_object(self):
        bad_jobs = [
            {"report": ["x"]},
            {"report": {"checks": "x"}},
            {"status": "running", "progress": ["x"]},
        ]
        for extra in bad_jobs:
            with self.subTest(extra=extra):
                self.jobs = []
                self.job(extra.pop("status", "failed"), **extra)
                code, out = self.run_cli("--json")
                self.assertEqual((code, json.loads(out)["state"]), (2, "ERROR"))
        self.jobs = []
        self.job("failed", report={"checks": [{"id": "code-linter", "status": "failed"}]})
        self.requests = "x"
        code, out = self.run_cli("--json")
        self.assertEqual((code, json.loads(out)["state"]), (2, "ERROR"))

    def test_server_errors_never_look_like_no_job(self):
        cases = [
            (200, {"unavailable": True, "total": 0, "queued": 0, "active": 0, "recent": []}),
            (401, {"error": "unauthorized"}),
            (503, None),
            (503, {"error": "x"}),
            (404, {"total": 0, "queued": 0, "active": 0, "recent": []}),
            (200, None),
            (200, {"recent": "nope"}),
        ]
        for status, body in cases:
            with self.subTest(status=status, body=body):
                code, out = self.run_cli(request=lambda *_a, s=status, b=body, **_k: (s, b))
                self.assertEqual(code, 2, out)
                self.assertTrue(out.startswith("CI Scope: ERROR — "))
                self.assertNotIn("NOT-TRACKED", out)
                self.assertNotIn(TOKEN, out)

    def test_unreachable_server_is_an_error_without_the_token(self):
        listener = socket.create_server(("127.0.0.1", 0))
        port = listener.getsockname()[1]
        listener.close()  # nothing listens there any more: a real refused connection
        with mock.patch.dict(os.environ, {"CI_SCOPE_URL": f"http://localhost:{port}"}):
            code, out = self.run_cli("--json", request=default_request)
        data = json.loads(out)
        self.assertEqual((code, data["state"]), (2, "ERROR"))
        self.assertIn("cannot reach the CI Scope server", data["detail"])
        self.assertIn("the CI Scope server did not answer; wait a minute", data["next"])
        self.assertNotIn(TOKEN, out)
        self.assertNotIn(AGENT, out)

    def test_usage_errors_are_error_lines_and_json_stays_one_object(self):
        code, out = self.run_cli("--bogus")
        self.assertEqual(code, 2)
        self.assertTrue(out.startswith("CI Scope: ERROR — unrecognized arguments: --bogus"), out)
        self.assertIn("\nnext: ", out)
        code, out = self.run_cli("--json", "--bogus")
        self.assertEqual((code, json.loads(out)["state"], json.loads(out)["exitCode"]), (2, "ERROR", 2))
        self.assertTrue(json.loads(out)["next"])
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(cli.main([], request=self.request), 2)
        self.assertTrue(out.getvalue().startswith("CI Scope: ERROR — "))

    def test_usage_hint_names_a_real_help_command(self):
        for argv, hint in (([], "(see ci-scope --help)"), (["wait"], "(see ci-scope --help)")):
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                self.assertEqual(cli.main(argv, request=self.request), 2)
            self.assertIn(hint, out.getvalue().splitlines()[0])


if __name__ == "__main__":
    import unittest

    unittest.main()
