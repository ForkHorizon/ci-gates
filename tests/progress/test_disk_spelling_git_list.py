"""git and the disk can spell one path differently: the gates see each file once and go by the disk's folder names."""

import json
import os
import subprocess
import unittest

from scripts.workflow_progress.git_paths import repo_files
from tests.progress import test_gates_git_list as gates


class DiskSpellingTests(gates.GitListCase):
    def index(self, name, text):
        """Add a file to git only, as a commit made on Linux would hold it."""
        command = ["git", "hash-object", "-w", "--stdin"]
        blob = subprocess.run(command, cwd=self.root, input=text, capture_output=True, text=True, check=True)
        entry = f"100644 {blob.stdout.strip()}\t{name}\0".encode()  # stdin: git composes the names in its arguments
        subprocess.run(["git", "update-index", "-z", "--index-info"], cwd=self.root, input=entry, check=True)

    def checkout(self):
        self.git("commit", "-qm", "made on Linux")
        self.git("checkout", "-q", "--force", "--detach", "HEAD")

    def test_a_folder_with_an_excluded_name_only_in_git_is_still_checked(self):
        config = self.root.parent / "config.json"
        config.write_text(json.dumps({"exclude": ["build/*", "build"]}), encoding="utf-8")
        for gate, (name, text) in gates.BAD.items():
            self.index(f"Build/{gate}.txt", "keep\n")
            self.index(f"build/{name}", text)
        self.checkout()
        if not (self.root / "Build/x.ts").exists():
            return  # this disk tells Build/ and build/ apart
        for gate, (name, _) in gates.BAD.items():
            for mode in ("new", "all"):
                with self.subTest(gate=gate, mode=mode):
                    _, reported, _ = self.run_gate(gate, "--mode", mode, "--git-mode", "committed")
                    self.assertIn(f"build/{name}", reported)
        for gate in ("forbidden", "duplicate"):
            _, reported, _ = self.run_gate(gate, "--mode", "all", "--config", str(config))
            self.assertIn(f"build/{gates.BAD[gate][0]}", reported)

    def test_an_unchanged_file_with_a_decomposed_name_is_not_new(self):
        self.git("config", "core.precomposeunicode", "true")  # the default of git init on a Mac
        for gate, (name, text) in gates.BAD.items():
            folder = "" if gate == "docs" else "cafe\u0301-"
            self.index(f"cafe\u0301/{folder}{name}", text)
        self.checkout()
        for gate in gates.GATES:
            with self.subTest(gate=gate):
                self.assertEqual(self.run_gate(gate)[:2], (0, set()))

    def test_two_spellings_of_a_file_with_a_hard_link_are_not_copies(self):
        self.write("Fresh.py", gates.BLOCK.replace("value_", "other_"))
        os.link(self.root / "Fresh.py", self.root.parent / "elsewhere.py")
        self.listing.write_bytes(b"Fresh.py\0fresh.py\0")
        for mode in ("new", "all"):
            self.assertEqual(self.run_gate("duplicate", "--mode", mode, "--files", str(self.listing))[0], 0)

    def test_one_name_of_each_file_is_left(self):
        self.write("Src/Foo.ts", "run()\n")
        if not (self.root / "src/foo.ts").exists():
            return  # this disk tells upper and lower case apart
        for listed, left in (
            ("SRC/Foo.ts Src/Foo.ts src/foo.ts", ["Src/Foo.ts"]),
            ("SRC/Foo.ts src/foo.ts", ["src/foo.ts"]),
            ("gone/A.ts gone/a.ts", ["gone/A.ts", "gone/a.ts"]),
        ):
            with self.subTest(listed=listed):
                self.listing.write_bytes(b"".join(name.encode() + b"\0" for name in listed.split()))
                self.assertEqual(repo_files(self.root, self.listing), left)


if __name__ == "__main__":
    unittest.main()
