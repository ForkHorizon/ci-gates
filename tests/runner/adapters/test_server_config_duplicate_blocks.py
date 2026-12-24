"""The owner's Ignored paths (server code-rules ignore list) also exclude files from duplicate-blocks."""

import subprocess
import tempfile
import unittest
from pathlib import Path

from scripts.ci_runner.ci_scope_adapters import commands_for
from scripts.ci_runner.server_config import build_check_specs
from scripts.duplicate_blocks import CheckOptions, check
from tests.runner.adapters.test_server_config import ROOT, config

IGNORE = ["internal/core/dbq/**", "web/src/api/generated.ts"]
BLOCK = "".join(f"value_{index} = compute({index})\n" for index in range(12))


class DuplicateBlocksOwnerIgnoreTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        value = config()
        value["lanes"]["code-rules"]["params"]["ignore"] = IGNORE
        self.spec = next(spec for spec in build_check_specs(value, self.base / "cfg") if spec.id == "duplicate-blocks")

    def write(self, relative):
        path = self.base / "repo" / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(BLOCK, encoding="utf-8")

    def duplicates(self):
        subprocess.run(["git", "init", "-q"], cwd=self.base / "repo", check=True)
        subprocess.run(["git", "add", "-A"], cwd=self.base / "repo", check=True)
        return check(self.base / "repo", CheckOptions("all", "worktree", "", "", 10, Path(self.spec.config)))

    def test_owner_ignore_list_excludes_nested_and_exact_paths(self):
        for relative in ("internal/core/dbq/jobs.sql.go", "internal/core/dbq/sub/more.go", "web/src/api/generated.ts"):
            self.write(relative)
        self.assertEqual(self.duplicates(), [])

    def test_paths_outside_the_ignore_list_are_still_checked(self):
        self.write("internal/core/dbq/jobs.sql.go")
        self.write("internal/core/jobs.go")
        self.write("web/src/api/client.ts")
        flagged = {match.split(":")[0] for pair in self.duplicates() for match in pair}
        self.assertEqual(flagged, {"internal/core/jobs.go", "web/src/api/client.ts"})

    def test_adapter_passes_the_server_config_outside_the_checkout(self):
        self.assertTrue(Path(self.spec.config).is_absolute())
        command = commands_for(self.spec, self.base / "repo", ROOT, ("a", "b"), "local")[-1]
        self.assertEqual(command[command.index("--config") + 1], self.spec.config)


if __name__ == "__main__":
    unittest.main()
