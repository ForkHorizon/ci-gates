"""ci-scope state mapping: jobs reply and owner requests to one state and exit code."""

import unittest

from scripts.ci_agent import ci_scope_agent_state as st

NOW = 1_800_000_000_000
HEAD = "a" * 40
OTHER = "b" * 40
REPO = "ForkHorizon/Example"


def job(status, **extra):
    found = {
        "id": f"forkhorizon%2fexample~7~{'c' * 40}~{HEAD}",
        "repository": "forkhorizon/example",
        "pullRequest": 7,
        "headSha": HEAD,
        "status": status,
        "createdAt": NOW - 600_000,
        "updatedAt": NOW - 1_000,
    }
    found.update(extra)
    return found


def reply(*jobs, seen=NOW - 5_000, queued=1, active=0):
    return {"total": len(jobs), "queued": queued, "active": active, "recent": list(jobs), "agentSeenAt": seen}


def failed(checks, completed=NOW - 300_000, environment=False):
    report = {"status": "failed", "summary": "x", "checks": checks, "completedAt": completed}
    if environment:
        report["environment"] = True
    return job("failed", report=report, updatedAt=completed + 500)  # the server records the end just after


PROTECTED = [{"id": "protected-files", "status": "failed", "required": True, "detail": "Cargo.toml changed"}]
RUNNER = [{"id": "test-protection", "status": "failed", "required": True, "detail": "x runner-config-changed y"}]
CODE = [{"id": "code-linter", "status": "failed", "required": True, "detail": "too long"}]


def request(status, number=11, **extra):
    found = {"id": number, "kind": "protected", "status": status, "pullRequest": 7, "headSha": HEAD, "decidedAt": None}
    found.update(
        {{"head": "headSha", "pull": "pullRequest", "decided": "decidedAt"}.get(k, k): v for k, v in extra.items()}
    )
    return found


class StateMappingTests(unittest.TestCase):
    def classify(self, data, requests=(), pushed=True):
        self.loaded = []

        def load(found):
            self.loaded.append(found)
            return list(requests)

        return st.classify(data, (REPO, HEAD), NOW, load, pushed)

    def assert_state(self, verdict, state, reason="", request_id=None):
        self.assertEqual(
            (verdict.state, verdict.exit_code, verdict.reason, verdict.request_id),
            (state, st.EXIT_CODES[state], reason, request_id),
        )

    def test_each_job_status_maps_to_its_contract_state(self):
        cases = [
            (job("succeeded", report={"status": "passed", "checks": []}), "PASSED", 0),
            (job("cancelled"), "CANCELLED", 1),
            (failed(CODE, environment=True), "ENVIRONMENT-ERROR", 1),
            (failed(CODE), "FAILED", 1),
            (job("queued"), "QUEUED", 3),
            (job("leased"), "RUNNING", 3),
            (job("running", progress=[{"id": "tests", "state": "running"}]), "RUNNING", 3),
        ]
        for found, state, code in cases:
            with self.subTest(status=found["status"], state=state):
                verdict = self.classify(reply(found))
                self.assertEqual((verdict.state, verdict.exit_code), (state, code))
                self.assertIs(verdict.job, found)

    def test_unavailable_is_a_server_error_never_not_tracked(self):
        verdict = self.classify({"unavailable": True, "total": 0, "queued": 0, "active": 0, "recent": []})
        self.assert_state(verdict, "ERROR", "server")
        self.assertIn("server", verdict.detail)

    def test_no_job_is_not_tracked_with_the_reason_proved_locally(self):
        self.assert_state(self.classify(reply(), pushed=False), "NOT-TRACKED", "not-pushed")
        self.assertIn("not pushed", self.classify(reply(), pushed=False).detail)
        for pushed in (True, None):
            verdict = self.classify(reply(), pushed=pushed)
            self.assert_state(verdict, "NOT-TRACKED")
            self.assertIn("no pull request, a draft", verdict.detail)

    def test_a_job_for_another_head_only_is_not_tracked(self):
        self.assert_state(self.classify(reply(job("succeeded", headSha=OTHER))), "NOT-TRACKED")

    def test_repository_letter_case_may_differ_from_origin(self):
        verdict = self.classify(reply(job("succeeded", repository="FORKHORIZON/example")))
        self.assert_state(verdict, "PASSED")

    def test_two_jobs_for_one_head_take_the_current_job(self):
        old = job("failed", createdAt=NOW - 900_000, report={"checks": CODE})
        new = job("succeeded", createdAt=NOW - 100_000)
        self.assertIs(self.classify(reply(old, new)).job, new)
        self.assertIs(self.classify(reply(new, old)).job, new)
        superseded_newer = job("queued", createdAt=NOW, superseded=True)
        self.assertIs(st.current_job([old, superseded_newer]), old)
        everyone_superseded = [dict(old, superseded=True), dict(superseded_newer)]
        self.assertIs(st.current_job(everyone_superseded), everyone_superseded[1])
        self.assertIsNone(st.current_job([]))

    def test_finished_job_without_report_and_missing_optional_fields(self):
        self.assert_state(self.classify(reply(job("succeeded", report=None))), "PASSED")
        self.assert_state(self.classify(reply(job("failed", report=None))), "FAILED")
        bare = {"repository": "forkhorizon/example", "headSha": HEAD, "status": "running"}
        verdict = self.classify(reply(bare))
        self.assert_state(verdict, "RUNNING")
        self.assertIn("starting", verdict.detail)

    def test_unknown_status_is_an_error(self):
        verdict = self.classify(reply(job("exploded")))
        self.assert_state(verdict, "ERROR")
        self.assertIn("exploded", verdict.detail)

    def test_agent_seen_at_decides_queued_or_offline(self):
        cases = [(None, "AGENT-OFFLINE"), (119_000, "QUEUED"), (120_000, "QUEUED"), (121_000, "AGENT-OFFLINE")]
        for age, state in cases:
            with self.subTest(age=age):
                seen = None if age is None else NOW - age
                self.assert_state(self.classify(reply(job("queued"), seen=seen)), state)

    def test_queued_detail_carries_the_whole_queue_counts(self):
        self.assertEqual(
            self.classify(reply(job("queued"), queued=0, active=0)).detail, "0 jobs queued, 0 running on the Mac"
        )
        self.assertEqual(
            self.classify(reply(job("queued"), queued=3, active=1)).detail, "3 jobs queued, 1 running on the Mac"
        )

    def test_owner_requests_are_fetched_only_for_a_failed_job(self):
        for found in (job("succeeded"), job("queued"), job("running"), failed(CODE, environment=True)):
            self.classify(reply(found))
            self.assertEqual(self.loaded, [])
        found = failed(PROTECTED)
        self.classify(reply(found))
        self.assertEqual(self.loaded, [found])


class OwnerGatedTests(unittest.TestCase):
    def classify(self, found, *requests):
        return st.classify(reply(found), (REPO, HEAD), NOW, lambda _job: list(requests), True)

    def check(self, verdict, state, reason="", request_id=None):
        self.assertEqual((verdict.state, verdict.reason, verdict.request_id), (state, reason, request_id))

    def test_pending_request_needs_the_owner(self):
        verdict = self.classify(failed(PROTECTED), request("pending", 12))
        self.check(verdict, "NEEDS-OWNER", "", 12)
        self.assertEqual(verdict.exit_code, 4)
        self.assertIn("#12", verdict.detail)

    def test_ordinary_failure_with_a_pending_protected_request_needs_the_owner(self):
        self.check(self.classify(failed(CODE), request("pending", 13)), "NEEDS-OWNER", "", 13)

    def test_approved_after_the_job_finished_asks_for_a_rerun(self):
        found = failed(PROTECTED, completed=NOW - 300_000)
        self.check(self.classify(found, request("approved", decided=NOW - 200_000)), "FAILED", "owner-approved", 11)
        self.check(self.classify(failed(RUNNER), request("approved", decided=NOW)), "FAILED", "owner-approved", 11)

    def test_mac_clock_behind_the_server_does_not_loop_reruns(self):
        found = failed(PROTECTED, completed=NOW - 300_000)
        found["updatedAt"] = NOW - 100_000  # the server saw it end after the approval: the rerun already ran
        self.check(self.classify(found, request("approved", decided=NOW - 200_000)), "FAILED", "owner-gated", 11)

    def test_approved_at_the_same_millisecond_is_plain_failed(self):
        found = failed(PROTECTED, completed=NOW - 300_000)
        found["updatedAt"] = NOW - 300_001
        self.check(self.classify(found, request("approved", decided=NOW - 300_000)), "FAILED", "owner-gated", 11)

    def test_approved_before_the_job_finished_is_plain_failed(self):
        found = failed(PROTECTED, completed=NOW - 300_000)
        for decided in (NOW - 400_000, NOW - 300_000, None):
            with self.subTest(decided=decided):
                self.check(self.classify(found, request("approved", decided=decided)), "FAILED", "owner-gated", 11)

    def test_rejected_request(self):
        self.check(self.classify(failed(PROTECTED), request("rejected", 14)), "FAILED", "owner-rejected", 14)

    def test_superseded_request_counts_as_no_request(self):
        self.check(self.classify(failed(PROTECTED), request("superseded")), "FAILED", "owner-gated")
        recent = failed(PROTECTED, completed=NOW - 30_000)
        self.check(self.classify(recent, request("superseded")), "NEEDS-OWNER", "recording")

    def test_no_request_yet_waits_sixty_seconds(self):
        self.check(self.classify(failed(PROTECTED, completed=NOW - 30_000)), "NEEDS-OWNER", "recording")
        self.check(self.classify(failed(PROTECTED, completed=NOW - 59_999)), "NEEDS-OWNER", "recording")
        self.check(self.classify(failed(PROTECTED, completed=NOW - 60_000)), "FAILED", "owner-gated")
        self.check(self.classify(failed(PROTECTED, completed=NOW - 90_000)), "FAILED", "owner-gated")
        self.check(self.classify(failed(CODE, completed=NOW - 30_000)), "FAILED")

    def test_requests_of_another_head_pull_request_or_kind_do_not_count(self):
        for other in (
            request("pending", head=OTHER),
            request("pending", pull=8),
            request("pending", kind="tests"),
            request("approved", kind="tests", decided=NOW),
            request("rejected", pull=8),
        ):
            with self.subTest(other=other):
                self.check(self.classify(failed(PROTECTED), other), "FAILED", "owner-gated")
                self.check(self.classify(failed(CODE), other), "FAILED")

    def test_owner_gated_needs_a_failed_gate_check(self):
        self.assertTrue(st.owner_gated({"checks": PROTECTED}))
        self.assertTrue(st.owner_gated({"checks": RUNNER}))
        self.assertTrue(
            st.owner_gated({"checks": [{"id": "t", "status": "failed", "detail": "test-build-config-changed"}]})
        )
        self.assertFalse(st.owner_gated({"checks": CODE}))
        self.assertFalse(st.owner_gated({"checks": [dict(PROTECTED[0], status="passed")]}))
        self.assertFalse(st.owner_gated(None))

    def test_matched_requests_are_reported(self):
        mine = request("pending", 15)
        verdict = self.classify(failed(PROTECTED), mine, request("pending", 16, pull=8))
        self.assertEqual(verdict.owner_requests, [mine])

    def test_every_contract_state_has_its_exit_code(self):
        expected = {
            "PASSED": 0,
            "FAILED": 1,
            "ENVIRONMENT-ERROR": 1,
            "CANCELLED": 1,
            "REJECTED": 1,
            "REVIEW": 1,
            "ERROR": 2,
            "QUEUED": 3,
            "RUNNING": 3,
            "AGENT-OFFLINE": 3,
            "NEEDS-OWNER": 4,
            "NOT-TRACKED": 5,
            "INCOMPLETE": 6,
        }
        for state, code in expected.items():
            with self.subTest(state=state):
                self.assertEqual(st.Verdict(state, "x").exit_code, code)
        self.assertEqual(set(st.EXIT_CODES), set(expected))


if __name__ == "__main__":
    unittest.main()
