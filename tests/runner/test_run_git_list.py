"""One run asks git for its files once, hands that list to the gates, and stops when git cannot give it."""

import hashlib
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts import ci_scope_run as run
from scripts.ci_agent import ci_scope_server as srv
from scripts.ci_policy.protected_files import fingerprint_file

RULES = {"maxFileLines": 600, "maxFunctionLines": 80, "maxNestingDepth": 4, "maxParameters": 5}
CONFIG = {
    "schema": 1,
    "repository": "ForkHorizon/Example",
    "version": 1,
    "observeOnly": False,
    "lanes": {
        "code-rules": {"enabled": True, "params": {**RULES, "ignore": [], "forbidSuppressions": True}},
        "agent-guard": {"enabled": True},
        "language": {"enabled": True, "adapters": ["go"]},
        "tests": {"enabled": False, "command": ""},
    },
    "protectedFiles": ["guard/**"],
    "mergeGate": {"requireGreen": True, "deleteBranchAfterMerge": False},
    "updatedBy": "owner",
    "updatedAt": 1,
}
LISTED_GATES = {"forbidden_constructs.py", "duplicate_blocks.py", "file_roles.py", "agent_docs_stable.py"}
KEPT = "guard/ключ é.sh"


class RunGitListTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        env = mock.patch.dict(os.environ, {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"})
        env.start()
        self.addCleanup(env.stop)
        self.root = Path(tmp.name)
        self.git("init", "-q")
        self.git("remote", "add", "origin", "git@github.com:ForkHorizon/Example.git")
        for name in (KEPT, "agent/go.mod", "ignored/go.mod", "a b.py"):
            (self.root / name).parent.mkdir(parents=True, exist_ok=True)
            (self.root / name).write_text("x\n", encoding="utf-8")
        (self.root / ".gitignore").write_text("ignored/\n", encoding="utf-8")
        self.baseline = {KEPT: fingerprint_file(KEPT, "x\n")}
        self.commands, self.lists = [], []

    def git(self, *args):
        subprocess.run(["git", *args], cwd=self.root, check=True, capture_output=True)

    def fetch(self, url, _token):
        if "/config?" in url:
            return {"config": CONFIG, "digest": hashlib.sha256(srv.canonical_config(CONFIG).encode()).hexdigest()}
        return {"baseline": {"files": [{"path": path, "fingerprint": mark} for path, mark in self.baseline.items()]}}

    def runner(self, command, _cwd):
        self.commands.append(command)
        if "--files" in command:
            self.lists.append(Path(command[command.index("--files") + 1]).read_bytes())
        return 0, ""

    def results(self):
        request = run.RunRequest(self.root, Path(run.__file__).resolve().parents[1])
        return run.run_checks(request, srv.Server("https://ci.example", "secret", self.fetch), self.runner)

    def listing_calls(self, code=None, output=None):
        """The `git ls-files -co` calls of the block; `code` and `output` replace git's answer."""
        calls, real = [], subprocess.run

        def spy(command, *args, **kwargs):
            if "ls-files" not in command or not any(part.startswith("-co") for part in command):
                return real(command, *args, **kwargs)
            calls.append(command)
            if code is None:
                return real(command, *args, **kwargs)
            return subprocess.CompletedProcess(command, code, output, b"fatal: index file corrupt")

        return calls, mock.patch("subprocess.run", spy)

    def test_git_lists_the_files_once_and_the_four_gates_get_the_list(self):
        calls, patched = self.listing_calls()
        with patched:
            self.results()
        self.assertEqual(calls, [["git", "ls-files", "-co", "--exclude-standard", "-z"]])
        with_list = {Path(command[1]).name for command in self.commands if "--files" in command}
        self.assertEqual(with_list, LISTED_GATES)
        self.assertEqual(len(self.lists), 4)
        names = {".gitignore", "a b.py", "agent/go.mod", KEPT}
        for content in self.lists:
            self.assertEqual({name.decode() for name in content.split(b"\0") if name}, names)

    def test_no_gate_runs_when_git_cannot_list_the_files(self):
        _, patched = self.listing_calls(128, b"")
        with patched, self.assertRaisesRegex(run.CliError, "index file corrupt"):
            self.results()
        self.assertEqual(self.commands, [])

    def test_an_empty_list_is_never_handed_to_a_gate(self):
        _, patched = self.listing_calls(0, b"")
        with patched:
            self.results()
        self.assertTrue(self.commands)
        self.assertEqual(self.lists, [])

    def test_protected_files_with_unusual_names_are_seen(self):
        self.assertEqual(self.results()[0]["status"], "passed")
        self.baseline = {}
        first = self.results()[0]
        self.assertEqual(first["status"], "failed")
        self.assertIn(KEPT, first["detail"])


if __name__ == "__main__":
    unittest.main()
