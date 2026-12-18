"""ci-scope target resolution (root, repository, head, repeated flags) and the shown-verdict marker."""

import os
import shlex
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts.ci_agent import ci_scope_agent_target as tg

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


class TargetAndMarkerTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        patcher = mock.patch.dict(os.environ, QUIET)  # resolve_target runs git: keep the user's git config out
        patcher.start()
        self.addCleanup(patcher.stop)

    def args(self, root=None, repository=None, head=None):
        return mock.Mock(root=root, repository=repository, head=head)

    def test_root_with_a_space_and_the_flags_it_repeats(self):
        repo = self.base / "with space"
        repo.mkdir()
        git(repo, "init", "-q")
        git(repo, "remote", "add", "origin", "https://github.com/Owner/Name.git")
        git(repo, "commit", "-q", "--allow-empty", "-m", "x")
        target = tg.resolve_target(self.args(root=str(repo / ".")))
        self.assertEqual((target.repository, target.root), ("Owner/Name", repo.resolve()))
        self.assertEqual(target.command("wait"), f"ci-scope wait --root {shlex.quote(str(repo.resolve()))}")
        self.assertIs(tg.is_pushed(target), False)

    def test_not_a_repository(self):
        with self.assertRaises(tg.CliError):
            tg.resolve_target(self.args(root=str(self.base)))
        target = tg.resolve_target(self.args(str(self.base), "Owner/Name", "a" * 40))
        self.assertIsNone(target.root)
        self.assertIsNone(tg.is_pushed(target))
        with self.assertRaises(tg.CliError):
            tg.resolve_target(self.args(str(self.base), "Owner/Name; rm -rf /", "a" * 40))

    def test_marker_name_carries_review_key_and_state(self):
        name = tg.marker_name("job", 12, 0, "PASSED")
        self.assertRegex(name, r"^[0-9a-f]{64}-12-0-PASSED$")
        self.assertTrue(tg.marker_name("job", 12, "k1", "REVIEW").endswith("-12-k1-REVIEW"))
        self.assertNotEqual(tg.marker_name("job", 12, 0, "NEEDS-OWNER"), tg.marker_name("job", 12, 0, "FAILED"))

    def test_old_markers_are_pruned(self):
        folder = self.base / ".cache/ci-scope/shown"
        folder.mkdir(parents=True)
        old, fresh = folder / "old", folder / "fresh"
        old.touch()
        fresh.touch()
        now = 2_000_000_000
        os.utime(old, (now - 8 * 86_400, now - 8 * 86_400))
        os.utime(fresh, (now - 6 * 86_400, now - 6 * 86_400))
        tg.write_marker(self.base, "new", now)
        self.assertEqual(sorted(p.name for p in folder.iterdir()), ["fresh", "new"])


if __name__ == "__main__":
    unittest.main()
