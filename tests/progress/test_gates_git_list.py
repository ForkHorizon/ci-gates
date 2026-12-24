"""The four source gates look only at files git lists: from the runner's --files list, else from git itself."""

import contextlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from scripts import agent_docs_stable, duplicate_blocks, file_roles, forbidden_constructs
from scripts.workflow_progress.git_paths import repo_files

GATES = {
    "forbidden": forbidden_constructs,
    "duplicate": duplicate_blocks,
    "roles": file_roles,
    "docs": agent_docs_stable,
}
BLOCK = "".join(f"value_{index} = compute({index})\n" for index in range(12))
OTHER_BLOCK = BLOCK.replace("value_", "other_")
SOURCE = f'"""The tracked original."""\n{BLOCK}'
# A file each gate reports: its name (without the folder) and its text.
BAD = {
    "forbidden": ("x.ts", "try { run() } catch {}\n"),
    "duplicate": ("copy.py", BLOCK),
    "roles": ("plain.py", "x = 1\n"),
    "docs": ("AGENTS.md", "Done 2026-03-03\n"),
}


class GitListCase(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        env = mock.patch.dict(os.environ, {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"})
        env.start()
        self.addCleanup(env.stop)
        self.root = Path(tmp.name).resolve() / "repo"
        self.root.mkdir()
        self.listing = self.root.parent / "git-files"
        self.git("init", "-q")
        self.git("config", "user.email", "t@example.com")
        self.git("config", "user.name", "Test")
        self.write(".gitignore", "ignored/\n")
        self.write("source.py", SOURCE)
        self.commit()

    def git(self, *args):
        subprocess.run(["git", *args], cwd=self.root, check=True, capture_output=True)

    def write(self, name, text):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")

    def commit(self):
        self.git("add", "-A")
        self.git("commit", "-q", "--allow-empty", "-m", "change")

    def bad(self, gate, folder):
        name, text = BAD[gate]
        self.write(f"{folder}/{name}", text)
        return f"{folder}/{name}"

    def run_gate(self, gate, *args):
        """Exit code, the reported paths, and the files of the repository the gate opened."""
        out, opened, real = io.StringIO(), set(), Path.read_text

        def read_text(path, *rest, **kwargs):
            if path.is_relative_to(self.root):
                opened.add(path.relative_to(self.root).as_posix())
            return real(path, *rest, **kwargs)

        with (
            contextlib.redirect_stdout(out),
            contextlib.redirect_stderr(out),
            mock.patch.object(Path, "read_text", read_text),
        ):
            code = GATES[gate].main(["--root", str(self.root), *args])
        self.output = out.getvalue()
        return code, {line.split(":")[0] for line in self.output.splitlines()}, opened


class GatesGitListTests(GitListCase):
    def test_ignored_file_is_neither_reported_nor_opened(self):
        for gate in GATES:
            path = self.bad(gate, "ignored")
            for mode in ("new", "all"):
                with self.subTest(gate=gate, mode=mode):
                    _, reported, opened = self.run_gate(gate, "--mode", mode)
                    self.assertNotIn(path, reported)
                    self.assertNotIn(path, opened)

    def test_same_file_is_reported_once_tracked(self):
        for gate in GATES:
            path = self.bad(gate, "ignored")
            self.git("add", "-f", path)
            with self.subTest(gate=gate):
                code, reported, _ = self.run_gate(gate)
                self.assertEqual(code, 1)
                self.assertIn(path, reported)
        self.git("commit", "-qm", "tracked")
        for gate in GATES:
            with self.subTest(gate=gate, committed=True):
                _, reported, _ = self.run_gate(gate, "--git-mode", "committed")
                self.assertIn(f"ignored/{BAD[gate][0]}", reported)

    def test_untracked_file_is_reported_in_worktree_mode_only(self):
        self.commit()  # HEAD~1...HEAD is empty
        for gate in GATES:
            path = self.bad(gate, f"new-{gate}")
            with self.subTest(gate=gate):
                self.assertIn(path, self.run_gate(gate)[1])
                self.assertEqual(self.run_gate(gate, "--git-mode", "committed")[0], 0)

    def test_folder_names_are_skipped_as_before(self):
        reported_in = {
            "node_modules": {"docs"},
            "tests": {"roles", "docs"},
            "deep/fixtures/a": {"roles", "docs"},
            "build": {"forbidden", "duplicate", "docs"},
            "deep/node_modules/a": {"docs"},
        }
        for folder, gates in reported_in.items():
            for gate in GATES:
                path = self.bad(gate, folder)
                self.commit()
                for args in (("--git-mode", "committed"), ("--mode", "all")):
                    with self.subTest(folder=folder, gate=gate, args=args):
                        self.assertEqual(path in self.run_gate(gate, *args)[1], gate in gates)

    def test_a_file_named_like_a_skipped_folder_is_not_skipped(self):
        for gate, name in (("forbidden", "vendor"), ("roles", "bin")):
            folder = f"kept/{name}.d"
            self.assertIn(self.bad(gate, folder), self.run_gate(gate)[1])

    def test_deleted_symlinked_and_moved_away_paths_are_skipped(self):
        for gate in GATES:
            self.bad(gate, "gone")
            self.bad(gate, "real")
            self.bad(gate, "swapped")
        self.commit()
        outside = self.root.parent / "outside"
        (self.root / "swapped").rename(outside)  # a listed path now behind a symlinked folder, outside the repository
        (self.root / "swapped").symlink_to(outside)
        for name, _ in BAD.values():
            (self.root / "gone" / name).unlink()
            (self.root / "links").mkdir(exist_ok=True)
            (self.root / "links" / name).symlink_to(self.root / "real" / name)
        self.git("add", "-A", "links")
        for gate, (name, _) in BAD.items():
            with self.subTest(gate=gate):
                code, reported, _ = self.run_gate(gate, "--mode", "all")
                self.assertEqual(code, 1, self.output)
                self.assertIn(f"real/{name}", reported)
                self.assertFalse({f"{folder}/{name}" for folder in ("gone", "links", "swapped")} & reported)

    def test_unusual_names_are_found(self):
        for gate in GATES:
            with self.subTest(gate=gate):
                path = self.bad(gate, "é ü/a b")
                self.assertIn(path, self.run_gate(gate)[1])
                self.assertIn(path, self.run_gate(gate, "--mode", "all")[1])

    def test_findings_are_printed_in_path_order(self):
        for gate in ("forbidden", "roles", "docs"):
            for folder in ("b", "a/z", "a"):
                self.bad(gate, folder)
            self.run_gate(gate)
            paths = [line.split(":")[0] for line in self.output.splitlines()]
            self.assertEqual(paths, sorted(paths))
            self.assertEqual(len(paths), 3)
            self.commit()

    def test_not_a_git_repository_is_an_error(self):
        with tempfile.TemporaryDirectory() as plain:
            for gate in GATES:
                for args in ((), ("--mode", "all")):
                    with self.subTest(gate=gate, args=args):
                        self.assertEqual(self.run_gate(gate, *args, "--root", plain)[0], 2)

    def test_a_file_in_a_merge_conflict_is_listed_once(self):
        blob = subprocess.run(
            ["git", "rev-parse", "HEAD:source.py"], cwd=self.root, check=True, capture_output=True, text=True
        ).stdout.strip()
        stages = "".join(f"100644 {blob} {stage}\tsource.py\n" for stage in (1, 2, 3))
        subprocess.run(
            ["git", "update-index", "--index-info"],
            cwd=self.root,
            check=True,
            text=True,
            input=f"0 {'0' * 40}\tsource.py\n{stages}",
        )
        self.assertEqual(repo_files(self.root), [".gitignore", "source.py"])

    def test_the_given_list_wins_and_git_is_not_asked_again(self):
        self.listing.write_bytes(b"source.py\0kept/x.ts\0kept/copy.py\0kept/plain.py\0kept/AGENTS.md\0")
        commands, real = [], subprocess.run

        def spy(command, *args, **kwargs):
            commands.append(command)
            return real(command, *args, **kwargs)

        for gate in GATES:
            kept, dropped = self.bad(gate, "kept"), self.bad(gate, "dropped")
            for mode in ("new", "all"):
                with self.subTest(gate=gate, mode=mode), mock.patch("subprocess.run", spy):
                    _, reported, _ = self.run_gate(gate, "--mode", mode, "--files", str(self.listing))
                    self.assertIn(kept, reported)
                    self.assertNotIn(dropped, reported)
        self.assertEqual([command for command in commands if "-co" in command], [])

    def test_the_tree_of_file_roles_uses_the_list_too(self):
        self.write("other.py", "x = 1\n")
        self.listing.write_bytes(b"source.py\0")
        self.assertEqual(self.run_gate("roles", "--tree", "--files", str(self.listing))[0], 0)
        self.assertEqual(self.output, "source.py - The tracked original.\n")

    def test_an_unusable_list_is_an_error_not_a_pass(self):
        for content in (None, b"", b"source.py\0kept/x."):  # missing, empty, cut short
            self.listing.unlink(missing_ok=True)
            if content is not None:
                self.listing.write_bytes(content)
            for gate in GATES:
                with self.subTest(gate=gate, content=content):
                    self.assertEqual(self.run_gate(gate, "--files", str(self.listing))[0], 2)

    def test_new_mode_opens_only_files_with_added_lines(self):
        for gate in ("forbidden", "roles", "docs"):
            self.bad(gate, "old")
        self.commit()
        for gate in ("forbidden", "roles", "docs"):
            with self.subTest(gate=gate):
                path = self.bad(gate, "new")
                code, reported, opened = self.run_gate(gate)
                self.assertEqual(code, 1)
                self.assertIn(path, reported)
                self.assertEqual({name for name in opened if name.startswith("old/")}, set())
                self.assertNotIn("source.py", opened)

    def test_file_roles_does_not_open_a_changed_file_that_is_not_new(self):
        self.write("old.py", "x = 1\n")
        self.commit()
        self.write("old.py", "x = 2\n")
        code, reported, opened = self.run_gate("roles")
        self.assertEqual((code, reported, opened), (0, set(), set()))

    def test_upper_case_suffix_of_an_agent_doc_is_checked(self):
        self.write("docs/AGENTS.MD", "Done 2026-03-03\n")
        self.assertEqual(self.run_gate("docs")[:2], (1, {"docs/AGENTS.MD"}))

    def test_a_copy_of_an_ignored_file_is_not_reported(self):
        self.write("ignored/original.py", OTHER_BLOCK)
        self.write("fresh.py", OTHER_BLOCK)
        self.assertEqual(self.run_gate("duplicate")[0], 0)
        self.git("add", "-f", "ignored/original.py")
        self.assertEqual(self.run_gate("duplicate")[0], 1)
        self.assertIn("fresh.py:1-12  duplicates  ignored/original.py:1-12", self.output)

    def test_config_patterns_match_folder_names_and_whole_paths(self):
        config = self.root.parent / "config.json"
        self.bad("duplicate", "legacy-code/deep")
        for pattern, skipped in (
            ("legacy-*", True),  # a glob on a folder name: the walk pruned the folder
            ("deep", True),
            ("legacy-code/", True),
            ("legacy-code/deep", True),
            ("copy.py", True),
            ("legacy", False),
            ("code/deep", False),
        ):
            config.write_text(json.dumps({"exclude": [pattern]}), encoding="utf-8")
            with self.subTest(pattern=pattern):
                self.assertEqual(self.run_gate("duplicate", "--config", str(config))[0], 0 if skipped else 1)


if __name__ == "__main__":
    unittest.main()
