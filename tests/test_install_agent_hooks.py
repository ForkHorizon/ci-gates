"""install_agent_hooks: merging into the Claude Code and Codex settings, backups, refusals and uninstall."""

import json
import os
import shlex
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts.hooks_installer import install_agent_hooks as agent

OWNER_SETTINGS = {
    "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "afplay /System/Library/Sounds/Glass.aiff"}]}]},
    "theme": "dark",
    "enabledPlugins": {"ponytail@ponytail": True},
}


def files(home):
    return {p.relative_to(home).as_posix(): p.read_bytes() for p in sorted(home.rglob("*")) if p.is_file()}


class AgentHookInstallerTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        self.cli = agent.cli_path(self.home)
        for folder in (".claude", ".codex"):
            (self.home / folder).mkdir()
        patcher = mock.patch.dict(os.environ)
        patcher.start()
        self.addCleanup(patcher.stop)
        for variable in ("CODEX_HOME", "CLAUDE_CONFIG_DIR"):
            os.environ.pop(variable, None)

    def write(self, rel, text):
        path = self.home / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")
        return path

    def json(self, rel):
        return json.loads((self.home / rel).read_text(encoding="utf-8"))

    def commands(self, rel, event):
        return [h["command"] for g in self.json(rel)["hooks"][event] for h in g["hooks"]]

    def backups(self):
        return [p for p in self.home.rglob("*") if ".ci-scope-backup-" in p.name]

    def test_empty_client_folders_get_every_hook_and_block(self):
        agent.run(self.home)
        base = shlex.quote(str(self.cli))
        self.assertEqual(self.commands(".claude/settings.json", "Stop"), [f"{base} hook stop --agent claude"])
        for event in ("PostToolUse", "PostToolUseFailure"):
            [group] = self.json(".claude/settings.json")["hooks"][event]
            self.assertEqual(group["matcher"], "Bash")
            self.assertEqual(group["hooks"][0]["command"], f"{base} hook pushed --agent claude")
            self.assertIs(group["hooks"][0]["asyncRewake"], True)
            self.assertEqual(group["hooks"][0]["timeout"], 3600)
        self.assertEqual(self.commands(".codex/hooks.json", "PostToolUse"), [f"{base} hook pushed --agent codex"])
        self.assertEqual(self.commands(".codex/hooks.json", "Stop"), [f"{base} hook stop --agent codex"])
        for notes in (".claude/CLAUDE.md", ".codex/AGENTS.md"):
            text = (self.home / notes).read_text(encoding="utf-8")
            self.assertEqual(text, f"{agent.BEGIN}\n{agent.INSTRUCTIONS}{agent.END}\n")
        self.assertIn("Bash timeout 600000 ms", agent.INSTRUCTIONS)

    def test_a_home_without_client_folders_is_left_alone(self):
        for folder in (".claude", ".codex"):
            (self.home / folder).rmdir()
        lines = agent.run(self.home)
        self.assertEqual(files(self.home), {})
        self.assertFalse((self.home / ".claude").exists() or (self.home / ".codex").exists())
        self.assertIn("~/.codex not found: skipped", lines)

    def test_absent_codex_folder_installs_claude_only(self):
        (self.home / ".codex").rmdir()
        agent.run(self.home)
        self.assertFalse((self.home / ".codex").exists())
        self.assertTrue((self.home / ".claude/settings.json").exists())

    def test_owner_settings_survive_twice_and_uninstall_restores_them_byte_for_byte(self):
        settings = self.write(".claude/settings.json", json.dumps(OWNER_SETTINGS, indent=2) + "\n")
        notes = self.write(".claude/CLAUDE.md", "# mine\n\nkeep this\n")
        agents_md = self.write(".codex/AGENTS.md", "")
        before = {p: p.read_bytes() for p in (settings, notes, agents_md)}
        agent.run(self.home)
        first = files(self.home)
        installed = self.json(".claude/settings.json")
        self.assertEqual(installed["theme"], "dark")
        self.assertEqual(installed["enabledPlugins"], OWNER_SETTINGS["enabledPlugins"])
        self.assertEqual(
            installed["hooks"]["Stop"][0], OWNER_SETTINGS["hooks"]["Stop"][0], "the owner's hook stays first"
        )
        self.assertEqual(len(installed["hooks"]["Stop"]), 2)
        self.assertEqual(list(installed), list(OWNER_SETTINGS), "top-level order kept")
        agent.run(self.home)
        self.assertEqual(files(self.home), first, "a second run changes nothing and writes no backup")
        agent.run(self.home, uninstall=True)
        for path, raw in before.items():
            self.assertEqual(path.read_bytes(), raw, path)
        self.assertEqual(self.json(".codex/hooks.json"), {}, "a file the install created stays, with nothing of ours")

    def test_old_entries_of_ours_anywhere_are_replaced_not_duplicated(self):
        base = shlex.quote(str(self.cli))
        mixed = {
            "hooks": {
                "PostToolUse": [
                    {
                        "matcher": "Bash",
                        "hooks": [
                            {"type": "command", "command": "mine.sh"},
                            {
                                "type": "command",
                                "command": "/old/hooks/ci-scope hook pushed --agent claude --record-only",
                            },
                        ],
                    }
                ]
            }
        }
        self.write(".claude/settings.json", json.dumps(mixed))
        agent.run(self.home)
        commands = self.commands(".claude/settings.json", "PostToolUse")
        self.assertEqual(commands, ["mine.sh", f"{base} hook pushed --agent claude"])
        agent.run(self.home, uninstall=True)
        self.assertEqual(self.commands(".claude/settings.json", "PostToolUse"), ["mine.sh"])

    def test_a_home_with_a_space_is_quoted_and_still_recognised_as_ours(self):
        home = self.home / "my home"
        (home / ".claude").mkdir(parents=True)
        agent.run(home)
        agent.run(home)
        [command] = [
            h["command"]
            for g in json.loads((home / ".claude/settings.json").read_text())["hooks"]["Stop"]
            for h in g["hooks"]
        ]
        self.assertEqual(shlex.split(command)[0], str(agent.cli_path(home)))
        agent.run(home, uninstall=True)
        self.assertEqual(json.loads((home / ".claude/settings.json").read_text(encoding="utf-8")), {})

    def test_invalid_json_refuses_and_changes_no_file(self):
        self.write(".claude/settings.json", json.dumps(OWNER_SETTINGS))
        self.write(".codex/hooks.json", "{ not json")
        before = files(self.home)
        with self.assertRaisesRegex(agent.AgentHookError, "not valid JSON"):
            agent.run(self.home)
        self.assertEqual(files(self.home), before, "settings.json and CLAUDE.md untouched too")

    def test_hooks_of_the_wrong_shape_refuse(self):
        self.write(".claude/settings.json", '{"hooks": {"Stop": {"oops": 1}}}')
        before = files(self.home)
        with self.assertRaisesRegex(agent.AgentHookError, "not an object of lists"):
            agent.run(self.home)
        self.assertEqual(files(self.home), before)

    def test_a_read_only_file_refuses_and_changes_no_file(self):
        notes = self.write(".codex/AGENTS.md", "mine\n")
        notes.chmod(0o444)
        self.addCleanup(notes.chmod, 0o644)
        with self.assertRaisesRegex(agent.AgentHookError, "read-only"):
            agent.run(self.home)
        self.assertEqual(files(self.home), {".codex/AGENTS.md": b"mine\n"})

    def test_a_symlinked_settings_file_keeps_its_link(self):
        real = self.write("dotfiles/settings.json", json.dumps(OWNER_SETTINGS))
        link = self.home / ".claude/settings.json"
        link.symlink_to(real)
        agent.run(self.home)
        self.assertTrue(link.is_symlink())
        self.assertIn("PostToolUse", json.loads(real.read_text(encoding="utf-8"))["hooks"])

    def test_every_backup_exists_before_the_first_write_and_a_rerun_recovers(self):
        self.write(".claude/settings.json", json.dumps(OWNER_SETTINGS))
        self.write(".claude/CLAUDE.md", "mine\n")
        self.write(".codex/AGENTS.md", "")
        before = files(self.home)
        with mock.patch.object(agent, "write_atomic", side_effect=OSError("disk full")), self.assertRaises(OSError):
            agent.run(self.home)
        backed = {p.name.split(".ci-scope-backup-")[0] for p in self.backups()}
        self.assertEqual(backed, {"settings.json", "CLAUDE.md", "AGENTS.md"})
        for backup in self.backups():
            original = backup.with_name(backup.name.split(".ci-scope-backup-")[0])
            self.assertEqual(backup.read_bytes(), before[original.relative_to(self.home).as_posix()])
        self.assertEqual({k: v for k, v in files(self.home).items() if "backup" not in k}, before)
        agent.run(self.home)
        self.assertIn("Stop", self.json(".claude/settings.json")["hooks"])
        self.assertEqual(len(self.backups()), 6, "the second run backs up again under a new name")

    def test_the_block_is_replaced_in_place(self):
        old = f"top\n\n{agent.BEGIN}\nold text\n{agent.END}\n\nbottom\n"
        self.write(".claude/CLAUDE.md", old)
        agent.run(self.home)
        text = (self.home / ".claude/CLAUDE.md").read_text(encoding="utf-8")
        self.assertEqual(text, f"top\n\n{agent.BEGIN}\n{agent.INSTRUCTIONS}{agent.END}\n\nbottom\n")

    def test_a_file_without_a_trailing_newline_is_kept_and_restored(self):
        self.write(".claude/CLAUDE.md", "no newline at the end")
        agent.run(self.home)
        text = (self.home / ".claude/CLAUDE.md").read_text(encoding="utf-8")
        self.assertTrue(text.startswith(f"no newline at the end\n{agent.BEGIN}\n"))
        agent.run(self.home, uninstall=True)
        self.assertEqual((self.home / ".claude/CLAUDE.md").read_text(encoding="utf-8"), "no newline at the end")

    def test_uninstall_after_a_manual_edit_removes_only_the_block_and_our_hooks(self):
        self.write(".claude/CLAUDE.md", "mine\n")
        agent.run(self.home)
        path = self.home / ".claude/CLAUDE.md"
        edited = path.read_text(encoding="utf-8").replace("act on its", "ALWAYS act on its") + "added after\n"
        path.write_text("edited before\n" + edited, encoding="utf-8")
        settings = self.json(".claude/settings.json")
        settings["hooks"]["Stop"].append({"hooks": [{"type": "command", "command": "late.sh"}]})
        settings["model"] = "opus"
        (self.home / ".claude/settings.json").write_text(json.dumps(settings), encoding="utf-8")
        agent.run(self.home, uninstall=True)
        self.assertEqual(path.read_text(encoding="utf-8"), "edited before\nmine\n\nadded after\n")
        self.assertEqual(
            self.json(".claude/settings.json"), {"hooks": {"Stop": [settings["hooks"]["Stop"][-1]]}, "model": "opus"}
        )

    def test_broken_markers_refuse(self):
        self.write(".codex/AGENTS.md", f"{agent.BEGIN}\nhalf a block\n")
        before = files(self.home)
        with self.assertRaisesRegex(agent.AgentHookError, "markers are broken"):
            agent.run(self.home)
        self.assertEqual(files(self.home), before)


if __name__ == "__main__":
    unittest.main()
