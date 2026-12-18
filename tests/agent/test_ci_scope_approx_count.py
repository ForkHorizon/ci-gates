"""ci-scope status marks a total that is partly remembered rather than listed."""

import unittest

from scripts.ci_agent import ci_scope_agent_state as st


class ApproxCountTests(unittest.TestCase):
    def test_a_remembered_total_reads_as_approximate(self):
        self.assertEqual(st.counts({"current": 120, "total": 458, "approx": True}), "[120/≈458]")
        self.assertEqual(st.counts({"current": 120, "total": 458}), "[120/458]")
        self.assertEqual(st.counts({"current": 3, "approx": True}), "[3]")
        self.assertEqual(st.counts({"current": 1, "total": 2, "approx": "yes"}), "[1/2]")


if __name__ == "__main__":
    unittest.main()
