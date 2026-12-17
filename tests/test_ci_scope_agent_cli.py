"""ci-scope status end to end with an injected server."""

import contextlib
import io
import json
import os
import shlex
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts import ci_scope_agent_cli as cli
from scripts.ci_agent import ci_scope_agent_target as tg

NOW = 1_800_000_000_000
TOKEN = "read-secret-value"
AGENT = "agent-secret-value"
QUIET = {
    "GIT_CONFIG_GLOBAL": os.devnull,
    "GIT_CONFIG_NOSYSTEM": "1",
    "GIT_AUTHOR_NAME": "t",
    "GIT_AUTHOR_EMAIL": "t@e",
    "GIT_COMMITTER_NAME": "t",
    "GIT_COMMITTER_EMAIL": "t@e",
}


def git(root, *args):
    return subprocess.run(
        ["git", *args], cwd=root, check=True, capture_output=True, text=True, env={**os.environ, **QUIET}
    ).stdout.strip()


class StatusFixture(unittest.TestCase):
    """A repository, a temporary HOME and an injected server; no tests of its own."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        self.repo = self.base / "my repo"
        self.repo.mkdir()
        git(self.repo, "init", "-q")
        git(self.repo, "remote", "add", "origin", "git@github.com:ForkHorizon/Example.git")
        git(self.repo, "commit", "-q", "--allow-empty", "-m", "x")
        self.head = git(self.repo, "rev-parse", "HEAD")
        env = {"HOME": str(self.base), "CI_SCOPE_URL": "https://ci.example", "CI_SCOPE_CONFIG_TOKEN": TOKEN}
        patcher = mock.patch.dict(os.environ, {**env, **QUIET, "CI_SCOPE_AGENT_TOKEN": AGENT})
        patcher.start()
        self.addCleanup(patcher.stop)
        self.calls = []
        self.jobs = []
        self.requests = []

    def request(self, url, header, token, body=None):
        self.assertEqual((header, token, body), ("x-ci-scope-config-token", TOKEN, None))
        self.calls.append(url)
        if "/changes/status?" in url:
            return 200, {"requests": self.requests}
        return 200, {
            "total": 1,
            "queued": 2,
            "active": 1,
            "recent": self.jobs,
            "agentSeenAt": NOW - 1_000,
            "stallMs": 0,
        }

    def run_cli(self, *argv, request=None, cwd=None):
        out = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.chdir(cwd or self.repo):
            code = cli.main(["status", *argv], request=request or self.request, clock=lambda: NOW / 1000)
        return code, out.getvalue()

    def job(self, status, **extra):
        found = {"id": f"x~7~b~{self.head}", "repository": "forkhorizon/example", "pullRequest": 7}
        found.update(headSha=self.head, status=status, createdAt=NOW - 9, updatedAt=NOW - 5, **extra)
        self.jobs.append(found)
        return found

    def markers(self):
        folder = self.base / ".cache/ci-scope/shown"
        return sorted(p.name for p in folder.iterdir()) if folder.exists() else []


class StatusCommandTests(StatusFixture):
    def test_status_from_the_repository_sends_the_filters(self):
        self.job("queued")
        code, out = self.run_cli()
        self.assertEqual(code, 3)
        self.assertTrue(out.startswith("CI Scope: QUEUED — 2 jobs queued, 1 running on the Mac\n"))
        self.assertIn(f"/api/ci/v2/local-gates/jobs?repository=ForkHorizon/Example&head={self.head}", self.calls[0])
        self.assertEqual(len(self.calls), 1)

    def test_status_from_another_directory_with_root_repeats_it(self):
        self.job("running", progressAt=NOW - 400_000, progress=[{"id": "tests", "state": "running", "current": 3}])
        code, out = self.run_cli("--root", str(self.repo), cwd=self.base)
        self.assertEqual(code, 3)
        self.assertIn(
            f"next: tests has not moved for 6m40s: run ci-scope rerun --root {shlex.quote(str(self.repo.resolve()))}",
            out,
        )

    def test_status_without_a_checkout_needs_repository_and_head(self):
        elsewhere = self.base / "plain"
        elsewhere.mkdir()
        self.job("succeeded")
        code, out = self.run_cli("--repository", "ForkHorizon/Example", "--head", self.head, cwd=elsewhere)
        self.assertEqual(code, 0, out)
        for missing in (["--repository", "ForkHorizon/Example"], ["--head", self.head], []):
            code, out = self.run_cli(*missing, cwd=elsewhere)
            self.assertEqual(code, 2)
            self.assertEqual(
                out,
                "CI Scope: ERROR — not a git repository: pass --root <repository>\n"
                "next: fix the error above, then run the same ci-scope command again\n",
            )

    def test_repository_and_head_given_in_the_repository_are_repeated(self):
        self.job("cancelled")
        code, out = self.run_cli("--repository", "ForkHorizon/Example", "--head", self.head)
        self.assertEqual(code, 1)
        self.assertIn(f"next: run ci-scope rerun --repository ForkHorizon/Example --head {self.head}\n", out)

    def test_another_checkout_without_head_says_so(self):
        code, out = self.run_cli("--repository", "Other/Repo")
        self.assertEqual(code, 2)
        self.assertIn("ERROR — the current directory is not a checkout of Other/Repo: pass --root", out)
        self.assertEqual(self.calls, [])

    def test_bad_head_is_a_usage_error(self):
        for head in ("abc123", "A" * 40, "g" * 40, self.head + "0"):
            code, out = self.run_cli("--head", head)
            self.assertEqual(code, 2)
            self.assertIn("ERROR — --head must be a full commit sha", out)
        self.assertEqual(self.calls, [])

    def test_failed_job_asks_for_owner_requests_with_the_jobs_repository_spelling(self):
        self.job("failed", report={"checks": [{"id": "protected-files", "status": "failed"}], "completedAt": NOW - 5})
        self.requests = [{"id": 4, "kind": "protected", "status": "pending", "pullRequest": 7, "headSha": self.head}]
        code, out = self.run_cli()
        self.assertEqual(code, 4)
        self.assertIn("repository=forkhorizon/example&head=", self.calls[1])
        self.assertIn("approve request #4", out)

    def test_not_pushed_commit(self):
        code, out = self.run_cli()
        self.assertEqual(code, 5)
        self.assertIn("NOT-TRACKED — commit", out)
        self.assertIn("is not pushed", out)

    def test_json_is_one_object_and_never_carries_a_token(self):
        self.job("failed", report={"checks": [{"id": "code-linter", "status": "failed", "detail": "x"}]})
        code, out = self.run_cli("--json")
        self.assertEqual(code, 1)
        data = json.loads(out)
        self.assertEqual((data["state"], data["exitCode"]), ("FAILED", 1))
        self.assertNotIn(TOKEN, out)
        self.assertNotIn(AGENT, out)

    def test_checkout_without_commits_names_the_real_problem(self):
        empty = self.base / "empty"
        empty.mkdir()
        git(empty, "init", "-q")
        git(empty, "remote", "add", "origin", "git@github.com:ForkHorizon/Example.git")
        code, out = self.run_cli("--root", str(empty))
        self.assertEqual(code, 2)
        self.assertIn("ERROR — the checkout has no commit yet", out)

    def test_job_without_id_prints_its_state_and_writes_no_marker(self):
        found = self.job("succeeded")
        del found["id"]
        code, out = self.run_cli()
        self.assertEqual(code, 0)
        self.assertTrue(out.startswith("CI Scope: PASSED"))
        self.assertEqual(self.markers(), [])

    def test_repository_of_another_checkout_never_names_the_current_one(self):
        self.job("failed", report={"checks": [{"id": "code-linter", "status": "failed"}]})
        for job in self.jobs:
            job["repository"] = "other/repo"
        code, out = self.run_cli("--repository", "Other/Repo", "--head", self.head)
        self.assertEqual(code, 1, out)
        self.assertIn("--root '<your checkout of Other/Repo>'", out)
        self.assertNotIn(str(self.repo.resolve()), out)
        code, out = self.run_cli("--repository", "forkhorizon/EXAMPLE")
        self.assertEqual(code, 5, out)
        self.assertIn("is not pushed", out)

    def test_module_imports_on_the_macs_system_python(self):
        # The Mac's /usr/bin/python3 is 3.9; elsewhere this checks the running interpreter.
        system = Path("/usr/bin/python3") if Path("/usr/bin/python3").exists() else Path(sys.executable)
        scripts = Path(cli.__file__).parent
        result = subprocess.run(
            [str(system), "-c", "import ci_scope_agent_cli"], cwd=scripts, capture_output=True, text=True, check=False
        )
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_another_root_without_head_says_so(self):
        other = self.base / "other"
        other.mkdir()
        git(other, "init", "-q")
        git(other, "remote", "add", "origin", "git@github.com:Other/Repo.git")
        code, out = self.run_cli("--root", str(other), "--repository", "ForkHorizon/Example")
        self.assertEqual(code, 2)
        self.assertIn("ERROR — --root is not a checkout of ForkHorizon/Example", out)
        self.assertEqual(self.calls, [])

    def test_marker_written_for_final_states_and_named_owner_requests_only(self):
        found = self.job("running")
        self.run_cli()
        found["status"] = "queued"
        self.run_cli()
        self.assertEqual(self.markers(), [])
        found.update(
            status="failed", report={"checks": [{"id": "protected-files", "status": "failed"}], "completedAt": NOW - 5}
        )
        code, out = self.run_cli()  # owner request still being recorded: no id, no marker
        self.assertEqual(code, 4)
        self.assertNotIn("ci-scope", out.splitlines()[0])
        self.assertEqual(self.markers(), [])
        self.requests = [{"id": 4, "kind": "protected", "status": "pending", "pullRequest": 7, "headSha": self.head}]
        self.run_cli()
        self.requests[0].update(status="rejected", decidedAt=NOW)
        self.run_cli()
        prefix = tg.marker_name(found["id"], NOW - 5, 0, "")
        self.assertEqual(self.markers(), [f"{prefix}FAILED", f"{prefix}NEEDS-OWNER"])


if __name__ == "__main__":
    unittest.main()
