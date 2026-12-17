"""install_hooks.py arguments (--agents, --uninstall) and the installed hook commands under a minimal PATH."""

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

from scripts.hooks_installer import install_agent_hooks as agent
from scripts import install_hooks


class InstallHooksArgumentTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        patcher = mock.patch.dict(os.environ, {"HOME": str(self.home)})
        patcher.start()
        self.addCleanup(patcher.stop)
        os.environ.pop("CI_SCOPE_HOOKS_DIR", None)
        self.install = self.patch("install", return_value=[Path("a")])
        self.cli = self.patch("install_agent_cli", return_value=[Path("b")])
        self.agents = self.patch_agents()

    def patch(self, name, **kwargs):
        patcher = mock.patch.object(install_hooks, name, **kwargs)
        self.addCleanup(patcher.stop)
        return patcher.start()

    def patch_agents(self):
        patcher = mock.patch.object(install_hooks.install_agent_hooks, "prepare", return_value=lambda: ["updated x"])
        self.addCleanup(patcher.stop)
        return patcher.start()

    def main(self, *argv):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = install_hooks.main(list(argv))
        return code, out.getvalue(), err.getvalue()

    def test_the_old_call_form_installs_into_the_given_folder_and_nothing_else(self):
        code, out, _ = self.main("/some/hooks")
        self.assertEqual(code, 0)
        self.install.assert_called_once_with(Path("/some/hooks"))
        self.cli.assert_called_once_with(Path("/some/hooks"))
        self.agents.assert_not_called()
        self.assertEqual(out, "Installed 2 files in /some/hooks\n")

    def test_no_argument_uses_the_default_folder(self):
        self.assertEqual(self.main()[0], 0)
        self.install.assert_called_once_with(self.home / ".config/ci-scope/hooks")
        self.agents.assert_not_called()

    def test_agents_installs_everything_then_the_agent_hooks(self):
        code, out, _ = self.main("--agents")
        self.assertEqual(code, 0)
        self.install.assert_called_once()
        self.agents.assert_called_once_with(self.home, self.home / ".config/ci-scope/hooks/ci-scope", uninstall=False)
        self.assertIn("updated x", out)

    def test_agents_uninstall_removes_the_agent_hooks_only(self):
        self.assertEqual(self.main("--agents", "--uninstall")[0], 0)
        self.install.assert_not_called()
        self.cli.assert_not_called()
        self.agents.assert_called_once_with(self.home, self.home / ".config/ci-scope/hooks/ci-scope", uninstall=True)

    def test_unknown_flags_and_uninstall_alone_are_usage_errors(self):
        for argv in (["--bogus"], ["--uninstall"]):
            code, _, err = self.main(*argv)
            self.assertEqual(code, 2, argv)
            self.assertIn("usage:", err)
        self.install.assert_not_called()
        self.agents.assert_not_called()

    def test_the_script_uses_the_module_beside_it_not_one_on_pythonpath(self):
        decoy = self.home / "other-checkout"
        (decoy / "scripts").mkdir(parents=True)
        (decoy / "scripts/install_agent_hooks.py").write_text('raise SystemExit("decoy loaded")\n', encoding="utf-8")
        script = Path(install_hooks.__file__).resolve()
        env = {**os.environ, "PYTHONPATH": str(decoy)}
        result = subprocess.run(
            [sys.executable, str(script), "--help"], env=env, capture_output=True, text=True, check=False
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("decoy", result.stdout + result.stderr)
        isolated = subprocess.run(
            [sys.executable, "-I", str(script), "--help"], capture_output=True, text=True, check=False
        )
        self.assertEqual(isolated.returncode, 0, isolated.stderr)  # -I leaves the script's folder off sys.path

    def test_a_refusal_exits_2_with_the_reason(self):
        self.agents.side_effect = install_hooks.install_agent_hooks.AgentHookError("x is not valid JSON")
        code, _, err = self.main("--agents")
        self.assertEqual((code, err), (2, "install_hooks: x is not valid JSON\n"))
        self.install.assert_not_called()
        self.cli.assert_not_called()


class InstalledCommandTests(unittest.TestCase):
    """Builds the real CLI into a temporary HOME and runs every installed command the way a hook would."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        for folder in (".claude", ".codex"):
            (self.home / folder).mkdir()
        self.env = {"HOME": str(self.home), "PATH": "/usr/bin:/bin", "GIT_CONFIG_GLOBAL": str(self.home / "gitconfig")}
        patcher = mock.patch.dict(
            os.environ, {"HOME": self.env["HOME"], "GIT_CONFIG_GLOBAL": self.env["GIT_CONFIG_GLOBAL"]}
        )
        patcher.start()
        self.addCleanup(patcher.stop)
        for variable in ("CODEX_HOME", "CLAUDE_CONFIG_DIR"):
            os.environ.pop(variable, None)
        self.hooks_dir = self.home / ".config/ci-scope/hooks"

    def hook(self, command, stdin):
        return subprocess.run(
            ["/bin/sh", "-c", command], input=stdin, env=self.env, cwd="/", capture_output=True, text=True, check=False
        )

    def repository(self):
        repo = self.home / "repo"
        for args in (
            ["init", "-q", str(repo)],
            ["-C", str(repo), "remote", "add", "origin", "https://github.com/o/r.git"],
        ):
            subprocess.run(["/usr/bin/git", *args], env=self.env, check=True)
        commit = ["-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "--allow-empty", "-m", "x"]
        subprocess.run(["/usr/bin/git", "-C", str(repo), *commit], env=self.env, check=True)
        return repo

    def test_every_hook_command_is_absolute_and_runs_with_a_minimal_path(self):
        install_hooks.install(self.hooks_dir)
        install_hooks.install_agent_cli(self.hooks_dir)
        agent.run(self.home)
        commands = {
            (rel, h["command"])
            for rel in (".claude/settings.json", ".codex/hooks.json")
            for groups in json.loads((self.home / rel).read_text(encoding="utf-8"))["hooks"].values()
            for g in groups
            for h in g["hooks"]
        }
        self.assertEqual(len(commands), 4, "PostToolUse and PostToolUseFailure share one command")
        stdin = json.dumps({"session_id": "s1", "cwd": "/", "tool_name": "Bash", "tool_input": {"command": "ls"}})
        for _, command in commands:
            self.assertEqual(shlex.split(command)[0], str(self.hooks_dir / "ci-scope"), command)
            result = self.hook(command, stdin)
            self.assertEqual(result.returncode, 0, (command, result.stderr))
        # a real push command: the hook must find git with the minimal PATH and record the target
        [pushed] = [c for rel, c in commands if rel.startswith(".codex") and " pushed " in c]
        push = {
            "session_id": "s2",
            "cwd": str(self.repository()),
            "tool_name": "Bash",
            "tool_input": {"command": "git push"},
        }
        self.assertEqual(self.hook(pushed, json.dumps(push)).returncode, 0)
        recorded = (self.home / ".cache/ci-scope/sessions/s2.json").read_text(encoding="utf-8")
        self.assertIn("o/r", recorded)

    def test_the_check_wrapper_runs_with_a_minimal_path_and_survives_a_removed_interpreter(self):
        install_hooks.install(self.hooks_dir)
        wrapper = self.hooks_dir / "ci-scope-check"
        self.assertIn(f"py={shlex.quote(sys.executable)}\n", wrapper.read_text(encoding="utf-8"))
        run = subprocess.run([str(wrapper), "--help"], env=self.env, cwd="/", capture_output=True, check=False)
        self.assertEqual(run.returncode, 0, run.stderr)
        with mock.patch.object(install_hooks.sys, "executable", "/gone/python3"):
            install_hooks.install(self.hooks_dir)
        env = {**self.env, "PATH": os.environ.get("PATH", "/usr/bin:/bin")}
        run = subprocess.run([str(wrapper), "--help"], env=env, cwd="/", capture_output=True, check=False)
        self.assertEqual(run.returncode, 0, run.stderr)
        with mock.patch.object(install_hooks.sys, "version_info", (3, 9, 6)):
            install_hooks.install(self.hooks_dir)
        self.assertIn("py=python3\n", wrapper.read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
