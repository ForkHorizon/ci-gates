"""A project that sets its own -derivedDataPath keeps it; xcodebuild exits 64 when the flag appears twice."""

import importlib.util
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
from quality_gates.swift_quality_support import SwiftProject

SPEC = importlib.util.spec_from_file_location("swift_compile_gate", ROOT / "scripts" / "swift-compile-gate.py")
COMPILE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(COMPILE)
XCODE = SwiftProject("xcode-project", project_path="App.xcodeproj", scheme="App")


class ProjectDerivedDataTests(unittest.TestCase):
    def test_project_derived_data_path_is_the_only_one(self):
        own = ["-jobs", "1", "-derivedDataPath", ".build/swift-compile-gate-derived-data"]
        config = {"xcodebuild_arguments": own, "swift_build_arguments": []}
        with tempfile.TemporaryDirectory() as root, mock.patch.object(COMPILE, "detect_project", return_value=XCODE):
            command = COMPILE.build_command(Path(root), config)
        self.assertEqual(command.count("-derivedDataPath"), 1)
        self.assertEqual(command[command.index("-derivedDataPath") + 1], ".build/swift-compile-gate-derived-data")


if __name__ == "__main__":
    unittest.main()
