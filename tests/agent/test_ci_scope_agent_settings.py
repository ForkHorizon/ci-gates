"""ci-scope plumbing: agent settings and the installer wrapper."""

import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from scripts.ci_agent import ci_scope_server as srv
from scripts import install_hooks

SECRET = "never-print-this-token"


class AgentSettingsTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.file = self.home / ".config/ci-scope/device.json"

    def write(self, data, mode=0o600):
        self.file.parent.mkdir(parents=True, exist_ok=True)
        self.file.write_text(json.dumps(data), encoding="utf-8")
        self.file.chmod(mode)

    def test_file_missing(self):
        with self.assertRaises(srv.ServerUnavailableError):
            srv.agent_settings({}, self.home)

    def test_wrong_permissions(self):
        self.write({"url": "https://ci.example", "token": "t", "agentToken": SECRET}, 0o644)
        with self.assertRaises(srv.CliError) as caught:
            srv.agent_settings({}, self.home)
        self.assertIn("chmod 600", str(caught.exception))

    def test_agent_token_from_file_env_or_missing(self):
        self.write({"url": "https://ci.example/", "token": "t", "agentToken": "a"})
        self.assertEqual(srv.agent_settings({}, self.home), ("https://ci.example", "t", "a"))
        self.assertEqual(srv.agent_settings({"CI_SCOPE_AGENT_TOKEN": "e"}, self.home), ("https://ci.example", "t", "e"))
        self.write({"url": "https://ci.example", "token": "t"})
        self.assertEqual(srv.agent_settings({}, self.home), ("https://ci.example", "t", ""))
        with self.assertRaises(srv.CliError) as caught:
            srv.require_agent_token("")
        self.assertEqual(
            str(caught.exception), "this device has no agent token (agentToken in ~/.config/ci-scope/device.json)"
        )
        self.assertEqual(srv.require_agent_token("a"), "a")

    def test_environment_settings_do_not_need_the_file(self):
        self.write({"url": "https://ci.example", "token": "t", "agentToken": SECRET}, 0o644)
        env = {"CI_SCOPE_URL": "https://ci.example", "CI_SCOPE_CONFIG_TOKEN": "t"}
        self.assertEqual(srv.agent_settings(env, self.home), ("https://ci.example", "t", ""))
        self.write({"url": "https://ignored.example", "token": "x", "agentToken": "from-file"})
        self.assertEqual(srv.agent_settings(env, self.home), ("https://ci.example", "t", "from-file"))
        self.file.write_text("not json", encoding="utf-8")
        self.assertEqual(srv.agent_settings(env, self.home), ("https://ci.example", "t", ""))
        self.assertEqual(srv.agent_settings({**env, "CI_SCOPE_AGENT_TOKEN": "a"}, self.home)[2], "a")

    def test_http_url_refused(self):
        self.write({"url": "http://ci.example", "token": "t", "agentToken": "a"})
        with self.assertRaises(srv.CliError):
            srv.agent_settings({}, self.home)


class AgentCliInstallTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        env = {"HOME": str(self.base), "GIT_CONFIG_GLOBAL": str(self.base / "gitconfig"), "GIT_CONFIG_NOSYSTEM": "1"}
        patcher = mock.patch.dict(os.environ, env)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.hooks = self.base / "hooks"
        self.bin = self.base / ".local/bin"

    def test_fresh_install_and_reinstall(self):
        self.bin.mkdir(parents=True)
        self.assertEqual(install_hooks.main([str(self.hooks)]), 0)
        wrapper = self.hooks / "ci-scope"
        self.assertTrue(os.access(wrapper, os.X_OK))
        check = subprocess.run(
            [wrapper], env={**os.environ, "CI_SCOPE_INSTALL_CHECK": "1"}, capture_output=True, text=True, check=True
        )
        self.assertEqual(check.stdout.strip(), "ci-scope-managed-hook")
        self.assertEqual(os.readlink(self.bin / "ci-scope"), str(wrapper))
        self.assertTrue((self.hooks / "ci-scope-check").exists())
        self.assertEqual(install_hooks.main([str(self.hooks)]), 0)
        self.assertEqual(os.readlink(self.bin / "ci-scope"), str(wrapper))

    def test_local_bin_absent(self):
        written = install_hooks.install_agent_cli(self.hooks)
        self.assertEqual(written, [self.hooks / "ci-scope"])
        self.assertFalse(self.bin.exists())

    def test_foreign_wrapper_is_refused(self):
        self.hooks.mkdir()
        (self.hooks / "ci-scope").write_text("#!/bin/sh\necho mine\n", encoding="utf-8")
        with self.assertRaises(install_hooks.InstallError):
            install_hooks.install_agent_cli(self.hooks)
        self.assertEqual(install_hooks.main([str(self.hooks)]), 2)
        self.assertEqual((self.hooks / "ci-scope").read_text(encoding="utf-8"), "#!/bin/sh\necho mine\n")
        self.assertFalse((self.hooks / "pre-commit").exists())

    def test_our_link_through_another_spelling_of_the_path_is_ours(self):
        self.bin.mkdir(parents=True)
        self.hooks.mkdir()
        alias = self.base / "alias"
        alias.symlink_to(self.hooks)
        (self.bin / "ci-scope").symlink_to(alias / "ci-scope")
        written = install_hooks.install_agent_cli(self.hooks)
        self.assertEqual(written, [self.hooks / "ci-scope", self.bin / "ci-scope"])

    def test_unwritable_local_bin_is_skipped_not_fatal(self):
        self.bin.mkdir(parents=True)
        self.bin.chmod(0o555)
        self.addCleanup(self.bin.chmod, 0o755)
        self.assertEqual(install_hooks.install_agent_cli(self.hooks), [self.hooks / "ci-scope"])
        self.assertEqual(install_hooks.main([str(self.hooks)]), 0)

    def test_a_write_error_after_the_hooks_is_reported_not_a_traceback(self):
        with mock.patch.object(
            install_hooks, "install_agent_cli", side_effect=PermissionError(13, "Permission denied")
        ):
            self.assertEqual(install_hooks.main([str(self.hooks)]), 2)

    def test_a_failed_build_never_replaces_the_installed_binary(self):
        install_hooks.install_agent_cli(self.hooks)
        before = (self.hooks / "ci-scope").read_bytes()
        failed_build = subprocess.CompletedProcess(args=["go", "build"], returncode=1, stdout="", stderr="build failed")
        with (
            mock.patch.object(install_hooks.subprocess, "run", return_value=failed_build),
            self.assertRaises(install_hooks.InstallError),
        ):
            install_hooks.install_agent_cli(self.hooks, Path("/elsewhere"))
        self.assertEqual((self.hooks / "ci-scope").read_bytes(), before)
        install_hooks.install_agent_cli(self.hooks)
        self.assertEqual(sorted(p.name for p in self.hooks.iterdir()), ["ci-scope"])

    def test_foreign_name_in_local_bin_is_left_alone(self):
        self.bin.mkdir(parents=True)
        (self.bin / "ci-scope").write_text("other tool\n", encoding="utf-8")
        written = install_hooks.install_agent_cli(self.hooks)
        self.assertEqual(written, [self.hooks / "ci-scope"])
        self.assertEqual((self.bin / "ci-scope").read_text(encoding="utf-8"), "other tool\n")


if __name__ == "__main__":
    unittest.main()
