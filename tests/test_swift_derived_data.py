"""Every xcodebuild the Swift gates run keeps DerivedData in the checkout's .build, not ~/Library/Developer."""

import importlib.util
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))
from quality_gates.swift_quality_support import SwiftProject


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


COMPILE = load("swift-compile-gate")
QUALITY = load("swift-quality-gate")
XCODE = SwiftProject("xcode-project", project_path="App.xcodeproj", scheme="App")


class SwiftDerivedDataTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.derived = str(self.root / ".build" / "DerivedData")

    def assert_derived_data(self, command):
        index = command.index("-derivedDataPath")
        self.assertEqual(command[index + 1], self.derived)

    def test_compile_gate_build(self):
        config = {"xcodebuild_arguments": [], "swift_build_arguments": []}
        with mock.patch.object(COMPILE, "detect_project", return_value=XCODE):
            self.assert_derived_data(COMPILE.build_command(self.root, config))

    def test_quality_gate_build(self):
        detect = mock.patch.object(QUALITY, "detect_project", return_value=XCODE)
        with detect, mock.patch.object(QUALITY, "run") as run:
            QUALITY.run_build(self.root, {})
        self.assert_derived_data(run.call_args.args[0])

    def test_dead_code_scan_leaves_derived_data_to_periphery(self):
        patches = (
            mock.patch.object(QUALITY, "detect_project", return_value=XCODE),
            mock.patch.object(QUALITY, "collect_swift_paths", return_value=[Path("A.swift")]),
            mock.patch.object(QUALITY, "ensure_periphery", return_value="periphery"),
            mock.patch.object(QUALITY, "run"),
        )
        with patches[0], patches[1], patches[2], patches[3] as run:
            QUALITY.run_dead_code(self.root, {})
        command = run.call_args.args[0]
        # periphery sets its own -derivedDataPath; xcodebuild fails if it is given twice.
        self.assertNotIn("-derivedDataPath", command)


if __name__ == "__main__":
    unittest.main()
