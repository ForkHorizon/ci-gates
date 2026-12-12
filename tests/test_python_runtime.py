import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PYTHON_VERSION = "3.11.9"


class PythonRuntimeProvisioningTests(unittest.TestCase):
    def test_repository_declares_supported_python_version(self):
        self.assertEqual((ROOT / ".python-version").read_text(encoding="utf-8").strip(), PYTHON_VERSION)


if __name__ == "__main__":
    unittest.main()
