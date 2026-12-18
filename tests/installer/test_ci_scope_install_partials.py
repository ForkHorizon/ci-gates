"""A killed install's half-built binary is cleaned up by the next install, a running one's is left alone."""

import os
import tempfile
import time
import unittest
from pathlib import Path

from scripts import install_hooks


class StalePartialTests(unittest.TestCase):
    def test_only_old_partials_are_removed(self):
        with tempfile.TemporaryDirectory() as directory:
            hooks = Path(directory)
            old, fresh, other = hooks / ".ci-scope.a1.partial", hooks / ".ci-scope.b2.partial", hooks / "ci-scope"
            for path in (old, fresh, other):
                path.write_bytes(b"x")
            past = time.time() - 7200
            os.utime(old, (past, past))
            os.utime(other, (past, past))
            install_hooks._remove_stale_partials(hooks)
            self.assertFalse(old.exists())
            self.assertTrue(fresh.exists())
            self.assertTrue(other.exists())


if __name__ == "__main__":
    unittest.main()
