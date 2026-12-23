"""Any GitHub Actions workflow file fails the CI Scope check until it is removed."""

import hashlib
import shutil
import tempfile
import unittest
from pathlib import Path

from scripts import ci_scope_run as run
from scripts.ci_agent import ci_scope_server as srv
from tests.runner.test_ci_scope_cli import CONFIG, git

REUSABLE = "jobs:\n  gate:\n    uses: ForkHorizon/ci-gates/.github/workflows/unity-quality.yml@main\n"
OLD_CHECKS = "name: CI Scope\njobs:\n  checks:\n    runs-on: [self-hosted, macOS, ARM64, ci-scope-unified]\n"
REASON = " (GitHub Actions is not used: CI Scope is the only check)"
OWN_CI = "name: ci\njobs:\n  test:\n    runs-on: [self-hosted, macOS, ARM64, ci-scope]\n"


class LegacyGateTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        git(self.root, "init", "-q")
        git(
            self.root,
            "remote",
            "add",
            "origin",
            "git@github.com:ForkHorizon/Example.git",
        )
        self.workflows = self.root / ".github/workflows"
        self.workflows.mkdir(parents=True)

    def results(self, code_rules=False):
        config = {
            **CONFIG,
            "protectedFiles": [],
            "lanes": {**CONFIG["lanes"], "code-rules": {**CONFIG["lanes"]["code-rules"], "enabled": code_rules}},
        }
        config["lanes"]["language"] = {"enabled": False, "adapters": []}

        def fetch(url, _token):
            if "/config?" in url:
                return {
                    "config": config,
                    "digest": hashlib.sha256(srv.canonical_config(config).encode()).hexdigest(),
                }
            return {"baseline": {"files": []}}

        request = run.RunRequest(self.root, Path(run.__file__).resolve().parents[1])
        return run.run_checks(
            request,
            srv.Server("https://ci.example", "secret", fetch),
            lambda c, r: (0, ""),
        )

    def detail(self):
        """The detail of the failed legacy-gates item, or None when there is no such item."""
        items = [item for item in self.results() if item["id"] == "legacy-gates"]
        if not items:
            return None
        detail = items[0]["detail"]  # the whole item: an extra key such as "deferred" would let a commit through
        self.assertEqual(items, [{"id": "legacy-gates", "status": "failed", "detail": detail}])
        return detail

    def test_every_workflow_fails_old_gate_or_project_ci(self):
        (self.workflows / "unity-quality-gate.yml").write_text(REUSABLE, encoding="utf-8")
        (self.workflows / "ci-scope-checks.yaml").write_text(OLD_CHECKS, encoding="utf-8")
        (self.workflows / "ci.yml").write_text(OWN_CI, encoding="utf-8")
        results = self.results()
        legacy = next(item for item in results if item["id"] == "legacy-gates")
        self.assertEqual(legacy["status"], "failed")
        self.assertEqual(
            legacy["detail"],
            "remove .github/workflows/ci-scope-checks.yaml, .github/workflows/ci.yml, "
            ".github/workflows/unity-quality-gate.yml" + REASON,
        )
        self.assertIn("legacy-gates: remove", run.verdict_line(results))

    def test_clean_project_has_no_legacy_item(self):
        self.assertNotIn("legacy-gates", [item["id"] for item in self.results()])

    def test_a_single_workflow_fails_whatever_it_contains(self):
        for name, text in {
            "ci.yml": OWN_CI,
            "x.yaml": "jobs:\n  a:\n    runs-on: ubuntu-24.04\n",
            "e.yml": "",
            "my ci.yml": OWN_CI,
            ".hidden.yml": OWN_CI,
            ".hidden.yaml": OWN_CI,
            ".yml": OWN_CI,
            "CI.YML": OWN_CI,
            "ci.Yaml": OWN_CI,
            "CI.YAML": OWN_CI,
        }.items():
            with self.subTest(name=name):
                file = self.workflows / name
                file.write_text(text, encoding="utf-8")
                detail = self.detail()
                file.unlink()
                self.assertEqual(detail, f"remove .github/workflows/{name}{REASON}")

    def test_yml_and_yaml_files_are_listed_in_one_sorted_list(self):
        for name in ("d.yml", "b.yml", "a.yml", "c.yaml", "aa.yaml"):
            (self.workflows / name).write_text(OWN_CI, encoding="utf-8")
        listed = ", ".join(f".github/workflows/{name}" for name in ("a.yml", "aa.yaml", "b.yml", "c.yaml", "d.yml"))
        self.assertEqual(self.detail(), f"remove {listed}{REASON}")

    def test_unreadable_file_and_symlinks_fail_without_being_read(self):
        unreadable = self.workflows / "x.yml"
        unreadable.write_text(OWN_CI, encoding="utf-8")
        unreadable.chmod(0)
        (self.workflows / "broken.yml").symlink_to("missing-target")
        (self.workflows / "folder-link.yaml").symlink_to(self.root)
        self.assertEqual(
            self.detail(),
            "remove .github/workflows/broken.yml, .github/workflows/folder-link.yaml, .github/workflows/x.yml" + REASON,
        )

    def test_a_folder_named_like_a_workflow_fails_because_it_can_hide_one(self):
        (self.workflows / "ci.yml").mkdir()
        (self.workflows / "ci.yml/x").write_text("", encoding="utf-8")
        self.assertEqual(self.detail(), "remove .github/workflows/ci.yml" + REASON)

    def test_workflows_behind_a_linked_folder_fail(self):
        self.workflows.rmdir()
        (self.root / "docs").mkdir()
        (self.root / "docs/ci.yml").write_text(OWN_CI, encoding="utf-8")
        self.workflows.symlink_to("../docs")
        self.assertEqual(self.detail(), "remove .github/workflows/ci.yml" + REASON)

    def test_the_other_checks_still_run_beside_the_failure(self):
        clean = [item["id"] for item in self.results(code_rules=True)]
        self.assertGreater(len(clean), 1)
        (self.workflows / "ci.yml").write_text(OWN_CI, encoding="utf-8")
        found = [item["id"] for item in self.results(code_rules=True)]
        self.assertEqual(found, ["protected-files", "legacy-gates", *clean[1:]])

    def test_files_github_does_not_run_are_ignored(self):
        for name in ("README.md", "ci.yml.disabled", "ci.yaml~", "notyml", "notyaml"):
            (self.workflows / name).write_text(OWN_CI, encoding="utf-8")
        for folder in (self.workflows / "sub", self.root / ".github/workflow"):
            folder.mkdir()
            (folder / "x.yml").write_text(OWN_CI, encoding="utf-8")
        (self.root / ".github/dependabot.yml").write_text("version: 2\n", encoding="utf-8")
        self.assertIsNone(self.detail())

    def test_workflows_that_is_a_file_or_absent_is_not_an_error(self):
        self.workflows.rmdir()
        self.assertIsNone(self.detail())
        self.workflows.write_text(OWN_CI, encoding="utf-8")
        self.assertIsNone(self.detail())
        shutil.rmtree(self.root / ".github")
        self.assertIsNone(self.detail())


if __name__ == "__main__":
    unittest.main()
