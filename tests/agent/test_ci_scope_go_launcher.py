"""The legacy entry point delegates execution to the Go CLI."""

import io
import json
import subprocess
import unittest
from unittest import mock

from scripts.ci_agent import ci_scope_go_cli


class GoLauncherTests(unittest.TestCase):
    def test_build_and_forward_preserve_arguments_and_exit_code(self):
        results = [subprocess.CompletedProcess([], 0), subprocess.CompletedProcess([], 5)]
        with mock.patch.object(ci_scope_go_cli.subprocess, "run", side_effect=results) as run:
            self.assertEqual(ci_scope_go_cli.main(["wait", "--json"]), 5)
        build, execute = run.call_args_list
        self.assertEqual(build.args[0][:2], ["go", "build"])
        self.assertEqual(execute.args[0][1:], ["wait", "--json"])
        self.assertEqual(build.args[0][build.args[0].index("-o") + 1], execute.args[0][0])

    def test_failed_build_does_not_run_a_binary(self):
        with (
            mock.patch.object(
                ci_scope_go_cli.subprocess, "run", return_value=subprocess.CompletedProcess([], 1)
            ) as run,
            mock.patch("sys.stdout", new_callable=io.StringIO) as out,
        ):
            self.assertEqual(ci_scope_go_cli.main(["status"]), 2)
        self.assertEqual(run.call_count, 1)
        self.assertEqual(out.getvalue().splitlines()[0], "CI Scope: ERROR — could not build the Go CLI")
        self.assertTrue(out.getvalue().splitlines()[-1].startswith("next: install Go"))

    def test_missing_go_answers_json_callers_with_one_object(self):
        with (
            mock.patch.object(ci_scope_go_cli.subprocess, "run", side_effect=FileNotFoundError("go")),
            mock.patch("sys.stdout", new_callable=io.StringIO) as out,
        ):
            self.assertEqual(ci_scope_go_cli.main(["status", "--js"]), 2)
        reply = json.loads(out.getvalue())
        self.assertEqual((reply["state"], reply["exitCode"], reply["job"]), ("ERROR", 2, None))
        self.assertTrue(reply["next"].startswith("install Go"))
