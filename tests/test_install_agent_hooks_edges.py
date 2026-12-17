"""install_agent_hooks edge cases from review: line endings, partial writes, ownership, modes, races, env dirs."""

import json
import os
import shlex
import stat
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts.hooks_installer import install_agent_hooks as agent


def files(home):
    return {p.relative_to(home).as_posix(): p.read_bytes() for p in sorted(home.rglob("*")) if p.is_file()}


class AgentHookEdgeTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        for folder in (".claude", ".codex"):
            (self.home / folder).mkdir()
        patcher = mock.patch.dict(os.environ)
        patcher.start()
        self.addCleanup(patcher.stop)
        for variable in ("CODEX_HOME", "CLAUDE_CONFIG_DIR"):
            os.environ.pop(variable, None)

    def write(self, rel, data):
        path = self.home / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data.encode("utf-8"))
        return path

    def handlers(self, rel, event):
        document = json.loads((self.home / rel).read_text(encoding="utf-8"))
        return [h["command"] for g in document["hooks"][event] for h in g["hooks"]]

    def test_crlf_lines_stay_crlf_and_uninstall_restores_them(self):
        notes = self.write(".claude/CLAUDE.md", "line1\r\nline2\r\n")
        agent.run(self.home)
        self.assertTrue(notes.read_bytes().startswith(b"line1\r\nline2\r\n\n" + agent.BEGIN.encode()))
        agent.run(self.home, uninstall=True)
        self.assertEqual(notes.read_bytes(), b"line1\r\nline2\r\n")

    def test_a_block_an_editor_turned_into_crlf_is_removed_without_a_stray_cr(self):
        notes = self.write(".claude/CLAUDE.md", "a\r\nb\r\n")
        agent.run(self.home)
        notes.write_bytes(notes.read_bytes().replace(b"\r\n", b"\n").replace(b"\n", b"\r\n"))
        agent.run(self.home, uninstall=True)
        self.assertEqual(notes.read_bytes(), b"a\r\nb\r\n")

    def test_json_that_cannot_be_written_as_utf8_refuses_before_any_write(self):
        self.write(".claude/CLAUDE.md", "mine\n")
        self.write(".codex/hooks.json", '{"x": "\\udc80"}')
        before = files(self.home)
        with self.assertRaisesRegex(agent.AgentHookError, "UTF-8"):
            agent.run(self.home)
        self.assertEqual(files(self.home), before)

    def test_a_crlf_block_stays_crlf_when_replaced_and_still_uninstalls_cleanly(self):
        notes = self.write(".claude/CLAUDE.md", "a\r\nb\r\n")
        agent.run(self.home)
        notes.write_bytes(notes.read_bytes().replace(b"\r\n", b"\n").replace(b"\n", b"\r\n"))
        converted = notes.read_bytes()
        agent.run(self.home)
        self.assertEqual(notes.read_bytes(), converted, "the reinstall keeps the CRLF block as it is")
        agent.run(self.home, uninstall=True)
        self.assertEqual(notes.read_bytes(), b"a\r\nb\r\n")

    def test_a_reinstall_keeps_our_group_where_it_was(self):
        agent.run(self.home)
        hooks = self.home / ".codex/hooks.json"
        document = json.loads(hooks.read_text(encoding="utf-8"))
        document["hooks"]["Stop"].append({"hooks": [{"type": "command", "command": "theirs.sh"}]})
        hooks.write_text(json.dumps(document), encoding="utf-8")
        agent.run(self.home, Path("/moved/hooks/ci-scope"))
        stop = self.handlers(".codex/hooks.json", "Stop")
        self.assertEqual(stop, ["/moved/hooks/ci-scope hook stop --agent codex", "theirs.sh"], "positions unchanged")

    def test_a_failed_second_write_leaves_backups_and_a_rerun_converges(self):
        self.write(".claude/settings.json", '{"theme": "dark"}\n')
        self.write(".claude/CLAUDE.md", "mine\n")
        real, calls = agent.write_atomic, []

        def second_fails(path, text):
            calls.append(path)
            if len(calls) == 2:
                raise OSError("disk full")
            real(path, text)

        with mock.patch.object(agent, "write_atomic", side_effect=second_fails), self.assertRaises(OSError):
            agent.run(self.home)
        self.assertEqual((self.home / ".claude/CLAUDE.md").read_text(encoding="utf-8"), "mine\n")
        agent.run(self.home)
        first = files(self.home)
        agent.run(self.home)
        self.assertEqual(files(self.home), first)
        self.assertEqual(len(self.handlers(".claude/settings.json", "Stop")), 1)

    def test_valid_json_that_is_not_an_object_refuses(self):
        self.write(".codex/hooks.json", "[1, 2]")
        before = files(self.home)
        with self.assertRaisesRegex(agent.AgentHookError, "not a JSON object"):
            agent.run(self.home)
        self.assertEqual(files(self.home), before)

    def test_a_folder_that_is_not_writable_refuses_before_any_write(self):
        self.write(".claude/CLAUDE.md", "mine\n")
        codex = self.home / ".codex"
        codex.chmod(0o555)
        self.addCleanup(codex.chmod, 0o755)
        with self.assertRaisesRegex(agent.AgentHookError, "read-only"):
            agent.run(self.home)
        self.assertEqual(files(self.home), {".claude/CLAUDE.md": b"mine\n"})

    def test_a_read_only_folder_with_existing_files_refuses_before_any_backup(self):
        self.write(".claude/settings.json", "{}")
        self.write(".codex/hooks.json", "{}")
        self.write(".codex/AGENTS.md", "")
        (self.home / ".codex").chmod(0o555)
        self.addCleanup((self.home / ".codex").chmod, 0o755)
        before = files(self.home)
        with self.assertRaisesRegex(agent.AgentHookError, "read-only"):
            agent.prepare(self.home)
        self.assertEqual(files(self.home), before, "not even a backup in ~/.claude")

    def test_a_copy_of_our_command_under_another_event_is_left_alone(self):
        theirs = {"SubagentStop": [{"hooks": [{"type": "command", "command": "/x/ci-scope hook stop --agent claude"}]}]}
        self.write(".claude/settings.json", json.dumps({"hooks": theirs}))
        agent.run(self.home)
        agent.run(self.home, uninstall=True)
        document = json.loads((self.home / ".claude/settings.json").read_text(encoding="utf-8"))
        self.assertEqual(document, {"hooks": theirs})

    def test_uninstall_keeps_a_file_that_held_only_ours_and_creates_no_file(self):
        self.write(".claude/settings.json", "{}")
        agent.run(self.home)
        agent.run(self.home, uninstall=True)
        self.assertEqual(json.loads((self.home / ".claude/settings.json").read_text(encoding="utf-8")), {})
        (self.home / ".claude/CLAUDE.md").unlink()
        agent.run(self.home, uninstall=True)
        self.assertFalse((self.home / ".claude/CLAUDE.md").exists(), "uninstall never creates a notes file")

    def test_uninstall_through_a_symlink_keeps_the_target(self):
        real = self.write("dotfiles/settings.json", "{}")
        (self.home / ".claude/settings.json").symlink_to(real)
        agent.run(self.home)
        agent.run(self.home, uninstall=True)
        self.assertTrue(real.exists())
        self.assertTrue((self.home / ".claude/settings.json").is_symlink())

    def test_only_the_exact_command_shape_is_ours(self):
        cli = shlex.quote(str(agent.cli_path(self.home)))
        own = [
            f"{cli} hook stop --agent claude && say hi",
            f"{cli} hook stop --agent gpt",
            "ci-scope hook stop --agent claude",
        ]
        groups = [{"hooks": [{"type": "command", "command": c} for c in own]}]
        self.write(".claude/settings.json", json.dumps({"hooks": {"Stop": groups}}))
        agent.run(self.home)
        self.assertEqual(self.handlers(".claude/settings.json", "Stop"), [*own, f"{cli} hook stop --agent claude"])
        agent.run(self.home, uninstall=True)
        self.assertEqual(self.handlers(".claude/settings.json", "Stop"), own)

    def test_entries_installed_from_another_hooks_folder_are_replaced(self):
        agent.run(self.home, Path("/custom/hooks/ci-scope"))
        agent.run(self.home)
        self.assertEqual(len(self.handlers(".claude/settings.json", "Stop")), 1)
        agent.run(self.home, Path("/custom/hooks/ci-scope"), uninstall=True)
        document = json.loads((self.home / ".claude/settings.json").read_text(encoding="utf-8"))
        self.assertEqual(document, {})

    def test_a_backup_of_a_private_file_is_private_even_when_the_copy_fails(self):
        settings = self.write(".claude/settings.json", '{"env": {"X": "y"}}')
        settings.chmod(0o600)
        with mock.patch.object(agent.os, "fsync", side_effect=OSError("io")), self.assertRaises(OSError):
            agent.run(self.home)
        self.assertEqual(list(self.home.rglob("*backup*")), [], "a failed copy is removed")
        agent.run(self.home)
        [backup] = list(self.home.rglob("settings.json.ci-scope-backup-*"))
        self.assertEqual(stat.S_IMODE(backup.stat().st_mode), 0o600)

    def test_a_file_changed_after_the_check_is_not_overwritten(self):
        settings = self.write(".claude/settings.json", "{}")
        apply = agent.prepare(self.home)
        settings.write_text('{"permissions": {"allow": ["Bash(ls)"]}}', encoding="utf-8")
        with self.assertRaisesRegex(agent.AgentHookError, "changed after it was checked"):
            apply()
        self.assertEqual(settings.read_text(encoding="utf-8"), '{"permissions": {"allow": ["Bash(ls)"]}}')
        self.assertFalse((self.home / ".claude/CLAUDE.md").exists(), "no other file was written either")

    def test_a_config_folder_moved_by_its_variable_refuses(self):
        os.environ["CODEX_HOME"] = str(self.home / "elsewhere")
        with self.assertRaisesRegex(agent.AgentHookError, "CODEX_HOME is set"):
            agent.run(self.home)
        self.assertEqual(files(self.home), {})
        os.environ["CODEX_HOME"] = str(self.home / ".codex")
        agent.run(self.home)
        self.assertTrue((self.home / ".codex/hooks.json").exists())


if __name__ == "__main__":
    unittest.main()
