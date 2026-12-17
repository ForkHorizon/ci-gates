"""ci-scope output: first line, check lines, the next: rules, JSON."""

import json
import os
import shlex
import unittest
from pathlib import Path
from unittest import mock

from scripts.ci_agent import ci_scope_agent_format as fmt
from scripts.ci_agent import ci_scope_agent_state as st
from scripts.ci_agent.ci_scope_agent_target import Target

NOW = 1_800_000_000_000
HEAD = "a" * 40
HOME = Path("/home/agent")
ROOT = Path("/work/my repo")
PLAIN = Target(ROOT, "ForkHorizon/Example", HEAD)
FLAGGED = Target(
    ROOT, "ForkHorizon/Example", HEAD, ("--root", str(ROOT), "--repository", "ForkHorizon/Example", "--head", HEAD)
)


def running(current=None, total=None, stalled_ms=0):
    check = {"id": "tests", "state": "running", "step": "cargo test"}
    if current is not None:
        check["current"] = current
    if total is not None:
        check["total"] = total
    return {"id": "x", "headSha": HEAD, "status": "running", "progressAt": NOW - stalled_ms, "progress": [check]}


def verdict(state, **extra):
    return st.Verdict(state, extra.pop("detail", "detail"), **extra)


class NextLineTests(unittest.TestCase):
    def setUp(self):
        patcher = mock.patch.dict(os.environ, {"CI_SCOPE_HOOKS_DIR": ""})
        patcher.start()
        self.addCleanup(patcher.stop)

    def next(self, found, target=PLAIN):
        return fmt.next_line(found, target, NOW, HOME)

    def test_counted_check_may_be_rerun_after_five_minutes_without_progress(self):
        early = self.next(verdict("RUNNING", job=running(5, 125, 299_000)))
        self.assertNotIn("rerun", early)
        self.assertIn("ci-scope wait", early)
        late = self.next(verdict("RUNNING", job=running(5, 125, 300_000)))
        self.assertIn("ci-scope rerun", late)
        self.assertNotIn("wait", late)

    def test_uncounted_check_is_never_rerun(self):
        line = self.next(verdict("RUNNING", job=running(None, 125, 20 * 60_000)))
        self.assertNotIn("ci-scope rerun", line)
        self.assertIn("do not rerun", line)
        self.assertIn("(Bash timeout 600000 ms)", line)

    def test_code_failure_names_the_local_check_with_root(self):
        line = self.next(verdict("FAILED"))
        self.assertIn(shlex.join(["/home/agent/.config/ci-scope/hooks/ci-scope-check", "--root", str(ROOT)]), line)
        self.assertIn("--json", line)
        self.assertIn("clipped to 240 characters", line)
        self.assertIn(
            "--root '<your checkout of ForkHorizon/Example>'",
            self.next(verdict("FAILED"), Target(None, "ForkHorizon/Example", HEAD)),
        )

    def test_code_failure_with_head_checks_that_commit_not_the_working_tree(self):
        job = {"id": f"forkhorizon%2fexample~7~{'b' * 40}~{HEAD}"}
        line = self.next(verdict("FAILED", job=job), FLAGGED)
        self.assertIn(f"--root '{ROOT}' --event pull_request --base {'b' * 40} --repository", line)
        self.assertIn(f"--head {HEAD} --json", line)
        self.assertNotIn("--event", self.next(verdict("FAILED", job=job)))

    def test_code_failure_follows_the_installers_hooks_folder(self):
        with mock.patch.dict(os.environ, {"CI_SCOPE_HOOKS_DIR": "/opt/hooks"}):
            self.assertIn("/opt/hooks/ci-scope-check --root", self.next(verdict("FAILED")))
        with mock.patch.dict(os.environ, {"CI_SCOPE_HOOKS_DIR": ""}):
            self.assertIn("/home/agent/.config/ci-scope/hooks/ci-scope-check", self.next(verdict("FAILED")))

    def test_owner_gated_failures_do_not_name_the_local_check(self):
        for reason, request_id, words in (
            ("owner-approved", 11, "approved request #11 but the check did not rerun: run ci-scope rerun"),
            ("owner-rejected", 12, "rejected request #12: remove that change with a new commit"),
            ("owner-gated", None, "no owner request is open"),
            ("owner-gated", 13, "failed again after the owner approved request #13"),
        ):
            with self.subTest(reason=reason, request_id=request_id):
                line = self.next(verdict("FAILED", reason=reason, request_id=request_id))
                self.assertIn(words, line)
                self.assertNotIn("ci-scope-check", line)
        self.assertNotIn("rerun", self.next(verdict("FAILED", reason="owner-gated", request_id=13)))

    def test_one_instruction_per_state(self):
        expected = {
            "PASSED": "nothing to do",
            "ENVIRONMENT-ERROR": "run ci-scope rerun",
            "CANCELLED": "run ci-scope rerun",
            "QUEUED": "run ci-scope wait",
            "AGENT-OFFLINE": "agent on the Mac is not running",
            "NOT-TRACKED": "open a pull request that is not a draft",
            "REVIEW": "ci-scope review --local",
            "INCOMPLETE": "do what the detail above asks",
            "ERROR": "fix the error above",
        }
        for state, words in expected.items():
            with self.subTest(state=state):
                self.assertIn(words, self.next(verdict(state)))
        self.assertIn("push the commit", self.next(verdict("NOT-TRACKED", reason="not-pushed")))

    def test_rejected_is_final_and_does_not_send_the_agent_to_wait(self):
        line = self.next(verdict("REJECTED"))
        self.assertIn("owner rejected", line)
        self.assertNotIn("wait", line)

    def test_running_between_checks_is_not_called_starting(self):
        job = {
            "headSha": HEAD,
            "status": "running",
            "progress": [{"id": "a", "state": "passed"}, {"id": "b", "state": "pending"}],
        }
        self.assertEqual(st.running_detail(job, NOW), f"1 checks finished, the next one is starting for {HEAD[:7]}")
        self.assertEqual(st.running_detail(dict(job, progress=[]), NOW), f"the check is starting for {HEAD[:7]}")

    def test_needs_owner_names_the_request_or_says_it_is_being_recorded(self):
        line = self.next(verdict("NEEDS-OWNER", request_id=21))
        self.assertIn("approve request #21 in the Inbox", line)
        self.assertIn("reruns by itself, then run ci-scope wait", line)
        self.assertIn("being recorded; run ci-scope status again", self.next(verdict("NEEDS-OWNER")))

    def test_every_named_command_repeats_root_repository_and_head(self):
        suffix = shlex.join(["--root", str(ROOT), "--repository", "ForkHorizon/Example", "--head", HEAD])
        cases = [
            verdict("QUEUED"),
            verdict("CANCELLED"),
            verdict("NEEDS-OWNER"),
            verdict("NEEDS-OWNER", request_id=3),
            verdict("FAILED", reason="owner-approved", request_id=3),
            verdict("RUNNING", job=running(5, 9, 400_000)),
            verdict("REVIEW"),
            verdict("ERROR"),
        ]
        for found in cases:
            with self.subTest(state=found.state, reason=found.reason):
                self.assertIn(suffix, self.next(found, FLAGGED))
        failed = self.next(verdict("FAILED"), FLAGGED)
        self.assertEqual(failed.count("--root"), 1)
        self.assertIn(f"--repository ForkHorizon/Example --head {HEAD} --json", failed)

    def test_no_flags_given_means_none_repeated(self):
        self.assertNotIn("--", self.next(verdict("CANCELLED")))


class FormatTests(unittest.TestCase):
    def test_running_line_shows_count_total_and_progress_age(self):
        text = fmt.render(verdict("RUNNING", job=running(20, 125, 40_000)), PLAIN, NOW, HOME)
        self.assertIn("  tests  running  cargo test  [20/125]  last progress 40s ago", text.splitlines())

    def test_counts_without_totals_and_totals_without_counts(self):
        self.assertEqual(st.counts({"current": 20}), "[20]")
        self.assertEqual(st.counts({"total": 125}), "[?/125]")
        self.assertEqual(st.counts({}), "")
        self.assertIn("[20]", fmt.render(verdict("RUNNING", job=running(20)), PLAIN, NOW, HOME))

    def test_long_and_non_ascii_detail(self):
        long = "é" * 500 + "\nsecond line"
        found = {"status": "failed", "report": {"checks": [{"id": "code-linter", "status": "failed", "detail": long}]}}
        lines = fmt.render(verdict("FAILED", job=found, detail="ошибка ✓"), PLAIN, NOW, HOME).splitlines()
        self.assertEqual(lines[0], "CI Scope: FAILED — ошибка ✓")
        check = lines[1]
        self.assertTrue(check.startswith("  code-linter  failed  "))
        self.assertTrue(check.endswith("…"))
        self.assertEqual(len(check), len("  code-linter  failed  ") + 240)
        self.assertTrue(lines[-1].startswith("next: "))

    def test_zero_checks(self):
        lines = fmt.render(verdict("PASSED", job={"status": "succeeded", "report": {"checks": []}}), PLAIN, NOW, HOME)
        self.assertEqual(len(lines.splitlines()), 2)

    def test_reserved_review_and_incomplete_states_are_printed(self):
        for state, code in (("REVIEW", 1), ("INCOMPLETE", 6)):
            with self.subTest(state=state):
                found = verdict(state, detail="1 finding to answer")
                lines = fmt.render(found, PLAIN, NOW, HOME).splitlines()
                self.assertEqual(lines[0], f"CI Scope: {state} — 1 finding to answer")
                self.assertTrue(lines[-1].startswith("next: "))
                data = json.loads(fmt.render_json(found, PLAIN, {}, (NOW, HOME)))
                self.assertEqual((data["state"], data["exitCode"]), (state, code))

    def test_json_has_the_contract_fields(self):
        found = verdict("RUNNING", job=running(5, 9, 12_000))
        data = json.loads(fmt.render_json(found, PLAIN, {"agentSeenAt": NOW - 1, "stallMs": 0}, (NOW, HOME)))
        self.assertEqual(
            set(data),
            {
                "state",
                "exitCode",
                "detail",
                "job",
                "sinceProgressMs",
                "agentSeenAt",
                "stallMs",
                "ownerRequests",
                "next",
            },
        )
        self.assertEqual((data["sinceProgressMs"], data["agentSeenAt"], data["stallMs"]), (12_000, NOW - 1, 0))

    def test_age_wording(self):
        self.assertEqual([st.age(v) for v in (0, 59_000, 125_000, 7_300_000)], ["0s", "59s", "2m05s", "2h01m"])


if __name__ == "__main__":
    unittest.main()
