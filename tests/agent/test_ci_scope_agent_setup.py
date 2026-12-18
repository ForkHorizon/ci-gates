"""ci-scope status with a broken local setup or odd server values: the cause is named, never blamed on the server."""

import json
import os
from unittest import mock

from scripts.ci_agent import ci_scope_agent_state as st
from tests.agent.test_ci_scope_agent_cli import NOW, StatusFixture
from tests.agent.test_ci_scope_agent_state import HEAD, PROTECTED, REPO, failed, reply, request


class SetupAndValueTests(StatusFixture):
    def test_an_unreadable_jobs_reply_says_wait(self):
        for body in ({}, {"recent": None}, {"recent": [1]}):
            with self.subTest(body=body):
                code, out = self.run_cli(request=lambda *_a, r=body, **_k: (200, r))
                self.assertEqual(code, 2, out)
                self.assertIn("next: the CI Scope server did not answer; wait a minute", out)

    def test_a_malformed_token_or_url_is_for_the_owner(self):
        for env in (
            {"CI_SCOPE_CONFIG_TOKEN": "zq9\nx"},
            {"CI_SCOPE_CONFIG_TOKEN": "zq9€"},
            {"CI_SCOPE_URL": "https://h:abc"},
            {"CI_SCOPE_URL": "https://"},
            {"CI_SCOPE_URL": "https://[::1"},
        ):
            with self.subTest(env=env), mock.patch.dict(os.environ, env):
                code, out = self.run_cli()
                self.assertEqual(code, 2, out)
                self.assertIn("tell the owner", out)
                self.assertNotIn("wait a minute", out)
                self.assertNotIn("zq9", out)

    def test_a_broken_checkout_or_missing_git_is_not_the_server(self):
        for argv, env in (
            (("--root", "~nosuchuser_zz/x"), {}),
            ((), {"PATH": "/nonexistent"}),
        ):
            with self.subTest(argv=argv, env=env), mock.patch.dict(os.environ, env):
                code, out = self.run_cli(*argv, "--json")
                found = json.loads(out)
                self.assertEqual((code, found["state"]), (2, "ERROR"), out)
                self.assertNotIn("server", found["detail"] + found["next"])

    def test_json_stays_valid_on_a_terminal_without_utf8(self):
        self.job("succeeded", report={"checks": [{"id": "a", "status": "passed", "detail": "boom \U0001f600"}]})
        code, out = self.run_cli("--json")
        self.assertEqual(code, 0)
        self.assertTrue(out.isascii(), out)
        self.assertEqual(json.loads(out)["state"], "PASSED")

    def test_progress_counts_never_add_lines(self):
        self.job(
            "running",
            progressAt=NOW - 1_000,
            progress=[{"id": "tests", "state": "running", "current": "1\nCI Scope: PASSED", "total": "3\nnext: x"}],
        )
        code, out = self.run_cli()
        self.assertEqual(code, 3, out)
        self.assertEqual(out.count("CI Scope: "), 1, out)
        self.assertEqual(out.count("next: "), 1, out)

    def test_an_applied_request_counts_as_approved(self):
        found = reply(failed(PROTECTED, completed=NOW - 300_000))
        verdict = st.classify(found, (REPO, HEAD), NOW, lambda _j: [request("applied", decided=NOW - 200_000)], True)
        self.assertEqual((verdict.state, verdict.reason, verdict.request_id), ("FAILED", "owner-approved", 11))
