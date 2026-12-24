"""duplicate-blocks reads the files git lists and nothing else, each of them once."""

import json
import os
import unittest

from tests.progress import test_gates_git_list as gates

OTHER_BLOCK = gates.BLOCK.replace("value_", "other_")


class DuplicateBlocksGitListTests(gates.GitListCase):
    def test_a_copy_of_an_ignored_file_is_not_reported(self):
        self.write("ignored/original.py", OTHER_BLOCK)
        self.write("fresh.py", OTHER_BLOCK)
        self.assertEqual(self.run_gate("duplicate")[0], 0)
        self.git("add", "-f", "ignored/original.py")
        self.assertEqual(self.run_gate("duplicate")[0], 1)
        self.assertIn("fresh.py:1-12  duplicates  ignored/original.py:1-12", self.output)

    def test_generated_and_compiled_names_are_skipped_and_suffix_case_does_not_matter(self):
        for name in ("copy.generated.py", "copy.compiled.py"):
            self.write(name, gates.BLOCK)
        self.assertEqual(self.run_gate("duplicate")[0], 0)
        self.write("COPY.PY", gates.BLOCK)
        self.write("X.TS", gates.BAD["forbidden"][1])
        self.assertIn("COPY.PY", self.run_gate("duplicate")[1])
        self.assertIn("X.TS", self.run_gate("forbidden")[1])
        self.assertIn("COPY.PY", self.run_gate("roles")[1])

    def test_one_file_listed_under_two_spellings_is_not_its_own_copy(self):
        self.write("Fresh.py", OTHER_BLOCK)
        self.listing.write_bytes(b"Fresh.py\0fresh.py\0source.py\0")
        for mode in ("new", "all"):
            self.assertEqual(self.run_gate("duplicate", "--mode", mode, "--files", str(self.listing))[0], 0)
        self.write("second.py", OTHER_BLOCK)  # a real copy is still found, whichever spelling git reported as added
        self.listing.write_bytes(b"FRESH.py\0Fresh.py\0second.py\0")
        _, reported, _ = self.run_gate("duplicate", "--files", str(self.listing))
        self.assertEqual(reported, {"Fresh.py", "second.py"})

    def test_two_hard_links_are_still_copies(self):
        self.write("one.py", OTHER_BLOCK)
        os.link(self.root / "one.py", self.root / "two.py")
        self.assertEqual(self.run_gate("duplicate")[1], {"one.py", "two.py"})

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
