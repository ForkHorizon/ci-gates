"""Git quotes a non-ASCII path unless asked for NUL-separated names; every list of files must still find it."""

import importlib.util
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from scripts.ci_scope_run import observed_files
from scripts.policy_signature_guard import find_changed_protected_files

SCRIPTS = Path(__file__).resolve().parents[2] / "scripts"
CLEAN_GIT = {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"}


def load_slop_review():
    spec = importlib.util.spec_from_file_location("slop_review", SCRIPTS / "slop-review.py")
    module = importlib.util.module_from_spec(spec)
    with patch.object(sys, "path", [str(SCRIPTS), *sys.path]):
        spec.loader.exec_module(module)
    return module


class UnusualFileNamesTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        env = patch.dict(os.environ, CLEAN_GIT)
        env.start()
        self.addCleanup(env.stop)
        self.git("init", "-q")
        self.git("commit", "-q", "--allow-empty", "-m", "base")

    def git(self, *args):
        identity = ["-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"]
        subprocess.run(["git", *identity, *args], cwd=self.root, check=True, capture_output=True)

    def write(self, *names):
        for name in names:
            (self.root / name).parent.mkdir(parents=True, exist_ok=True)
            (self.root / name).write_text("x\n", encoding="utf-8")

    def commit(self, *names):
        self.write(*names)
        self.git("add", "-A")
        self.git("commit", "-q", "-m", "change")

    def test_observed_files_lists_new_protected_files(self):
        # The first name sorts first and starts with a space, so stripping git's whole output would break it.
        names = [" lead/a.sh", "scripts/checks/a b.sh", 'scripts/checks/q"uote.sh', "scripts/checks/é.sh"]
        self.write(*names, "other.txt")
        observed = observed_files(self.root, ["scripts/checks/**", " lead/**"], {})
        self.assertEqual(observed, dict.fromkeys(names, "x\n"))
        self.git("add", "-A")
        self.assertEqual(observed_files(self.root, ["scripts/checks/**", " lead/**"], {}), observed)

    def test_signature_guard_finds_changed_protected_files(self):
        names = [" lead/ruff.toml", ".github/workflows/a b.yml", ".github/workflows/é.yml", "é/ruff.toml"]
        self.commit(*names, "other.txt")
        self.assertEqual(find_changed_protected_files(self.root, "HEAD~1", "HEAD"), names)

    def test_slop_review_lists_changed_files(self):
        self.commit("a b.py", "é.py", "other.txt")
        config = {"include_extensions": [".py"], "exclude_paths": []}
        slop_review = load_slop_review()
        self.addCleanup(os.chdir, Path.cwd())
        os.chdir(self.root)
        self.assertEqual(slop_review.changed_files("HEAD~1", "HEAD", config), ["a b.py", "é.py"])


if __name__ == "__main__":
    unittest.main()
