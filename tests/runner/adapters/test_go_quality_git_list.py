"""go-quality takes its modules from the git file list, never from the disk."""

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "scripts"))
from ci_runner.ci_scope_adapters import commands_for, skip_reason
from ci_runner.ci_scope_worker import RunContext, run_check


class GoModulesFromGitTests(unittest.TestCase):
    def setUp(self):
        env = mock.patch.dict(os.environ, {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"})
        env.start()
        self.addCleanup(env.stop)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name) / "repo"
        self.listing = Path(tmp.name) / "git-files"
        for name in ("app/go.mod", "app/tool/go.mod", "app/.hidden/go.mod", "vendor/x/go.mod", "cache/go.mod"):
            self.write(name)
        (self.root / ".gitignore").write_text("cache/\n", encoding="utf-8")
        subprocess.run(["git", "init", "-q"], cwd=self.root, check=True)

    def write(self, name):
        (self.root / name).parent.mkdir(parents=True, exist_ok=True)
        (self.root / name).write_text("module m\n", encoding="utf-8")

    def modules(self, workdir=".", **params):
        spec = type("Check", (), {"type": "go-quality", "workdir": workdir, "config": None, "params": params})()
        self.commands = commands_for(spec, self.root, ROOT, ("base", "head"))
        return [command[3] for command in self.commands if command[-3:] == ["golangci-lint", "run", "./..."]]

    def test_ignored_module_is_not_found_and_a_tracked_one_is(self):
        self.assertEqual(self.modules(), ["app", "app/tool"])
        subprocess.run(["git", "add", "-f", "cache/go.mod"], cwd=self.root, check=True)
        self.assertEqual(self.modules(), ["app", "app/tool", "cache"])

    def test_the_runners_list_is_used_without_asking_git(self):
        self.listing.write_bytes(b"app/go.mod\0app/go.mod.bak\0gone/go.mod\0")
        with mock.patch("subprocess.run", side_effect=AssertionError("git was asked")):
            self.assertEqual(self.modules(files=str(self.listing)), ["app"])

    def test_only_modules_below_the_workdir_count(self):
        self.assertEqual(self.modules("app"), [".", "tool"])
        self.assertEqual(self.modules("app/tool"), ["."])
        self.assertEqual(self.modules("docs"), [])
        self.assertIn("no go.mod", skip_reason(self.commands))

    def test_a_symlinked_or_differently_spelled_workdir_still_finds_its_modules(self):
        (self.root / "link").symlink_to("app")
        self.assertEqual(self.modules("link"), [".", "tool"])
        if (self.root / "APP").exists():  # a disk that ignores case
            self.assertEqual(self.modules("APP"), [".", "tool"])

    def test_a_module_behind_a_symlinked_go_mod_still_counts(self):
        (self.root / "linked").mkdir()
        (self.root / "linked/go.mod").symlink_to(self.root / "app/go.mod")
        self.assertIn("linked", self.modules())

    def test_an_upper_case_go_mod_does_not_hide_its_module(self):
        self.listing.write_bytes(b"app/GO.MOD\0")
        (self.root / "app/go.mod").rename(self.root / "app/GO.MOD")
        self.assertEqual(self.modules(files=str(self.listing)), ["app"])

    def test_folder_names_go_by_the_disk(self):
        self.write("Build/go.mod")
        if (self.root / "build").exists():  # a disk that ignores case
            self.listing.write_bytes(b"app/go.mod\0build/go.mod\0")
            self.assertEqual(self.modules(files=str(self.listing)), ["app", "Build"])

    def test_a_git_failure_is_one_failed_check_of_the_manifest_runner(self):
        (self.root / ".git/index").write_bytes(b"not an index")
        spec = SimpleNamespace(
            id="go", type="go-quality", workdir=".", config=None, params={}, resources=(), required=True
        )
        args = SimpleNamespace(base="base", head="head", event="pull_request", timeout=5)
        manifest = SimpleNamespace(root=self.root)
        result = run_check(spec, RunContext(args, manifest, ROOT, self.listing.parent / "out", {}))
        self.assertEqual(result["status"], "infra_error")
        self.assertIn("cannot list the files", result["detail"])


if __name__ == "__main__":
    unittest.main()
