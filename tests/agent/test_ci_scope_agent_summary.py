"""A failed check without failed checks (the server stopped it before any ran) shows the server's reason."""

import unittest

from scripts.ci_agent import ci_scope_agent_state as st
from tests.agent.test_ci_scope_agent_state import HEAD, NOW, REPO, job, reply

REASON = "this repository is registered with CI Scope but has no protected-files baseline yet"


class FailedWithoutChecksTests(unittest.TestCase):
    def test_the_server_summary_is_the_detail(self):
        report = {"status": "failed", "checks": [], "completedAt": NOW - 9, "summary": f"CI Scope: FAILED — {REASON}"}
        verdict = st.classify(reply(job("failed", report=report)), (REPO, HEAD), NOW, lambda _j: [], True)
        self.assertEqual(verdict.state, "FAILED")
        self.assertIn(REASON, verdict.detail)
        self.assertNotIn("CI Scope: FAILED", verdict.detail)

    def test_no_summary_keeps_the_plain_detail(self):
        report = {"status": "failed", "checks": [], "completedAt": NOW - 9}
        verdict = st.classify(reply(job("failed", report=report)), (REPO, HEAD), NOW, lambda _j: [], True)
        self.assertEqual(verdict.detail, f"the check failed for {HEAD[:7]}")


if __name__ == "__main__":
    unittest.main()
