import contextlib
import hashlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts import ci_scope_cli as cli
from scripts import ci_scope_run as run
from scripts.ci_agent import ci_scope_server as srv
from scripts.ci_policy.protected_files import fingerprint_file

CARGO = '[workspace.lints.rust]\nunsafe_code = "forbid"\n'
CONFIG = {
    "schema": 1,
    "repository": "ForkHorizon/Example",
    "version": 1,
    "observeOnly": False,
    "lanes": {
        "code-rules": {
            "enabled": True,
            "params": {
                "maxFileLines": 600,
                "maxFunctionLines": 80,
                "maxNestingDepth": 4,
                "maxParameters": 5,
                "ignore": [],
                "forbidSuppressions": True,
            },
        },
        "agent-guard": {"enabled": False},
        "language": {"enabled": True, "adapters": ["rust"]},
        "tests": {"enabled": False, "command": ""},
    },
    "protectedFiles": ["Cargo.toml", "**/Cargo.toml"],
    "mergeGate": {"requireGreen": True, "deleteBranchAfterMerge": False},
    "updatedBy": "owner",
    "updatedAt": 1,
}

IDS_WITHOUT_TESTS = {
    "protected-files",
    "code-linter",
    "forbidden-constructs",
    "duplicate-blocks",
    "file-roles",
    "rust-quality",
}


def git(root, *args):
    subprocess.run(["git", *args], cwd=root, check=True, capture_output=True)


class CliTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        git(self.root, "init", "-q")
        git(self.root, "remote", "add", "origin", "git@github.com:ForkHorizon/Example.git")
        (self.root / "Cargo.toml").write_text(CARGO, encoding="utf-8")
        self.baseline = {"Cargo.toml": fingerprint_file("Cargo.toml", CARGO)}
        self.commands = []

    def fetch(self, config=CONFIG, digest=None):
        def fake(url, token):
            self.assertEqual(token, "secret")
            if "/config?" in url:
                text = srv.canonical_config(config)
                return {"config": config, "digest": digest or hashlib.sha256(text.encode()).hexdigest()}
            return {"baseline": {"files": [{"path": p, "fingerprint": f} for p, f in self.baseline.items()]}}

        return fake

    def runner(self, fail_on=None):
        def run(command, cwd):
            self.commands.append(command)
            return (1, "clippy: unused variable") if fail_on and fail_on in command else (0, "")

        return run

    def results(self, tier="push", **kwargs):
        runner = kwargs.pop("runner", self.runner())
        request = run.RunRequest(self.root, Path(run.__file__).resolve().parents[1], tier, **kwargs.pop("request", {}))
        return run.run_checks(request, srv.Server("https://ci.example", "secret", self.fetch(**kwargs)), runner)

    def test_clean_tree_passes_and_push_tier_runs_full_checks(self):
        results = self.results()
        self.assertEqual(
            [r["id"] for r in results],
            [
                "protected-files",
                "code-linter",
                "forbidden-constructs",
                "duplicate-blocks",
                "file-roles",
                "rust-quality",
            ],
        )
        self.assertTrue(all(r["status"] == "passed" for r in results))
        self.assertTrue(any(c[:2] == ["cargo", "clippy"] for c in self.commands))
        self.assertTrue(run.verdict_line(results).startswith("CI Scope: PASSED"))

    def test_pull_request_event_uses_the_given_revisions_and_repository(self):
        git(self.root, "remote", "remove", "origin")  # no origin remote: the repository is passed in
        results = self.results(
            request={"event": "pull_request", "revisions": ("a" * 40, "b" * 40), "repository": "ForkHorizon/Example"}
        )
        self.assertTrue(all(r["status"] == "passed" for r in results))
        linter = next(c for c in self.commands if any(str(part).endswith("code-linter.py") for part in c))
        self.assertIn("changed", linter)
        self.assertIn("a" * 40, linter)
        self.assertIn("b" * 40, linter)

    def test_pull_request_event_needs_both_revisions(self):
        env = {"CI_SCOPE_URL": "https://ci.example", "CI_SCOPE_CONFIG_TOKEN": "secret"}

        with mock.patch.dict(os.environ, env):
            self.assertEqual(
                cli.main(["--root", str(self.root), "--event", "pull_request", "--base", "a"], fetch=self.fetch()), 2
            )

    def test_commit_tier_skips_full_checks(self):
        ids = [r["id"] for r in self.results(tier="commit")]
        self.assertNotIn("rust-quality", ids)
        self.assertFalse(any(c[:2] == ["cargo", "clippy"] for c in self.commands))

    def test_weakened_lint_section_fails_the_protected_files_check(self):
        (self.root / "Cargo.toml").write_text(CARGO + 'dead_code = "allow"\n', encoding="utf-8")
        results = self.results(tier="commit")
        self.assertEqual(results[0]["status"], "failed")
        self.assertIn("modified Cargo.toml", results[0]["detail"])
        self.assertIn("protected-files: modified Cargo.toml", run.verdict_line(results))
        self.assertIn("open a PR", run.verdict_line(results))

    def test_hook_does_not_block_on_protected_files_but_the_cli_does(self):
        (self.root / "Cargo.toml").write_text(CARGO + 'dead_code = "allow"\n', encoding="utf-8")
        env = {"CI_SCOPE_URL": "https://ci.example", "CI_SCOPE_CONFIG_TOKEN": "secret"}
        argv = ["--root", str(self.root), "--tier", "commit"]

        with mock.patch.dict(os.environ, env):
            self.assertEqual(cli.main([*argv, "--hook"], fetch=self.fetch(), runner=self.runner()), 0)
            self.assertEqual(cli.main(argv, fetch=self.fetch(), runner=self.runner()), 1)

    def test_only_runner_config_findings_are_deferred_to_the_pr_gate(self):
        config = "apps/web/package.json  high  runner-config-changed  package.json scripts.test changed\n"
        edit = "a/test_x.py  high  test-modified  existing test file has removed or changed lines\n"
        self.assertTrue(run._only_runner_config(config))
        self.assertFalse(run._only_runner_config(config + edit))
        self.assertFalse(run._only_runner_config("boom"))

    def test_requests_flag_prints_the_owner_requests_and_runs_no_checks(self):
        env = {"CI_SCOPE_URL": "https://ci.example", "CI_SCOPE_CONFIG_TOKEN": "secret"}
        reply = {
            "requests": [
                {
                    "id": 7,
                    "status": "approved",
                    "kind": "protected",
                    "pullRequest": 29,
                    "headSha": "a0d92377ae66",
                    "paths": ["modified Cargo.lock"],
                }
            ]
        }
        urls = []

        def fetch(url, token):
            urls.append(url)
            return reply

        with mock.patch.dict(os.environ, env), contextlib.redirect_stdout(io.StringIO()) as out:
            code = cli.main(["--root", str(self.root), "--requests", "--repository", "Org/Repo"], fetch=fetch)

        self.assertEqual(code, 0)
        self.assertIn("#7 approved protected PR #29 a0d92377: modified Cargo.lock", out.getvalue())
        self.assertEqual(urls, ["https://ci.example/api/ci/v2/changes/status?repository=Org/Repo"])
        self.assertEqual(self.commands, [])

    def test_deleted_protected_file_fails(self):
        (self.root / "Cargo.toml").unlink()
        self.assertIn("deleted Cargo.toml", self.results(tier="commit")[0]["detail"])

    def test_failing_command_is_reported_with_its_output(self):
        results = self.results(runner=self.runner(fail_on="clippy"))
        failed = [r for r in results if r["status"] == "failed"]
        self.assertEqual([r["id"] for r in failed], ["rust-quality"])
        self.assertIn("unused variable", run.verdict_line(results))

    def test_a_passed_test_check_says_how_many_tests_ran_and_how_many_fewer_than_expected(self):
        config = {**CONFIG, "lanes": {**CONFIG["lanes"], "tests": {"enabled": True, "command": "cargo test"}}}

        def counting(done, total):
            def run_one(command, cwd):
                if command[-1] == "cargo test":
                    run.TESTS_RUN.update(done=done, total=total)
                return 0, ""

            return run_one

        def tests_result(runner):
            return [r for r in self.results(config=config, runner=runner) if r["id"] not in IDS_WITHOUT_TESTS]

        passed = [(r["status"], r["detail"]) for r in tests_result(counting(9, 9))]
        self.assertEqual(passed, [("passed", "9 tests passed")])
        self.assertEqual(
            [r["detail"] for r in tests_result(counting(7, 9))], ["7 of 9 tests passed: 2 fewer than expected"]
        )
        self.assertEqual({r["detail"] for r in self.results()}, {""})

    def test_run_command_reports_the_tests_it_counted_against_the_remembered_total(self):
        script = "print('test_a (m.T) ... ok'); print('test_b (m.T) ... ok')"
        command = [sys.executable, "-c", script]
        with tempfile.TemporaryDirectory() as cache, mock.patch.dict(os.environ, {"XDG_CACHE_HOME": cache}):
            run.remember_total(command, self.root, 5)
            self.assertEqual(run.run_command(command, self.root)[0], 0)
            self.assertEqual(run.TESTS_RUN, {"done": 2, "total": 5})

    def test_a_check_with_nothing_to_run_is_skipped_with_its_reason_not_passed(self):
        config = {**CONFIG, "lanes": {**CONFIG["lanes"], "language": {"enabled": True, "adapters": ["go"]}}}
        go = {r["id"]: r for r in self.results(config=config)}["go-quality"]
        self.assertEqual((go["status"], go["detail"]), ("skipped", "go-quality skipped: no go.mod in the project"))
        self.assertFalse(any("golangci-lint" in command for command in self.commands))
        self.assertIn("go-quality: go-quality skipped", run.verdict_line([go]))
        env = {"CI_SCOPE_URL": "https://ci.example", "CI_SCOPE_CONFIG_TOKEN": "secret"}
        with mock.patch.dict(os.environ, env), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(cli.main(["--root", str(self.root)], fetch=self.fetch(config), runner=self.runner()), 1)
            hook = ["--root", str(self.root), "--hook"]
            self.assertEqual(cli.main(hook, fetch=self.fetch(config), runner=self.runner()), 0)

    def test_a_tampered_config_digest_is_refused(self):
        with self.assertRaises(srv.CliError):
            self.results(digest="0" * 64)

    def test_verdict_for_no_results_is_a_failure(self):
        self.assertIn("FAILED", run.verdict_line([]))
        self.assertIn("FAILED", run.verdict_line([{"id": "a", "status": "skipped", "detail": ""}]))

    def test_repository_slug_comes_from_the_origin_remote(self):
        self.assertEqual(run.repository_slug(self.root), "ForkHorizon/Example")

    def test_device_settings(self):
        self.assertEqual(
            srv.device_settings({"CI_SCOPE_URL": "https://ci.example/", "CI_SCOPE_CONFIG_TOKEN": "t"}),
            ("https://ci.example", "t"),
        )
        with self.assertRaises(srv.CliError):
            srv.device_settings({"CI_SCOPE_URL": "http://evil.example", "CI_SCOPE_CONFIG_TOKEN": "t"})
        home = self.root / "home"
        (home / ".config/ci-scope").mkdir(parents=True)
        file = home / ".config/ci-scope/device.json"
        file.write_text(json.dumps({"url": "https://ci.example", "token": "t"}), encoding="utf-8")
        file.chmod(0o644)
        with self.assertRaises(srv.CliError):
            srv.device_settings({}, home)
        file.chmod(0o600)
        self.assertEqual(srv.device_settings({}, home), ("https://ci.example", "t"))
        with self.assertRaises(srv.ServerUnavailableError):
            srv.device_settings({}, self.root / "nowhere")

    def test_digest_matches_the_typescript_default_config(self):
        # Config and digest produced by CI-Scope-Web defaultProjectConfig + canonicalConfig.
        config = json.loads(
            '{"schema":1,"repository":"ForkHorizon/Example","version":1,"observeOnly":false,"lanes":{"code-rules":{"enabled":true,"params":{"maxFileLines":600,"maxFunctionLines":80,"maxNestingDepth":4,"maxParameters":5,"ignore":[],"forbidSuppressions":true}},"agent-guard":{"enabled":true},"language":{"enabled":false,"adapters":[]},"tests":{"enabled":false,"command":""}},"protectedFiles":["Cargo.toml","**/Cargo.toml","clippy.toml","rustfmt.toml","deny.toml","rust-toolchain.toml","tsconfig.json",".eslintrc*","eslint.config.*","package.json","ruff.toml",".ruff.toml","pyproject.toml",".swiftlint.yml",".swift-format",".golangci.yml",".github/**"],"mergeGate":{"requireGreen":true,"deleteBranchAfterMerge":false},"updatedBy":"owner","updatedAt":1700000000000}'
        )
        digest = "b0dc9ff8f006aaa056eb86aa2bb4a887e14ed7864e6cf462933ef82fecc7110f"
        self.assertEqual(hashlib.sha256(srv.canonical_config(config).encode()).hexdigest(), digest)

    def test_canonical_config_matches_the_server_form(self):
        self.assertEqual(
            srv.canonical_config({"b": [1, {"z": 1, "a": 2}], "a": "é"}), '{"a":"é","b":[1,{"a":2,"z":1}]}\n'
        )


if __name__ == "__main__":
    unittest.main()
