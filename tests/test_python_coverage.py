from __future__ import annotations

import configparser
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
COVERAGE_CONFIG = ROOT / "configs" / "coverage.ini"
COVERAGE_THRESHOLD = "90"


class PythonCoverageGateTests(unittest.TestCase):
    def test_coverage_config_exists_and_is_parseable(self):
        parser = configparser.ConfigParser()
        with COVERAGE_CONFIG.open(encoding="utf-8") as stream:
            parser.read_file(stream)
        self.assertTrue(parser.has_section("run"))
        self.assertTrue(parser.has_section("report"))

    def test_coverage_config_measures_branches(self):
        parser = configparser.ConfigParser()
        parser.read(COVERAGE_CONFIG)
        self.assertEqual(parser.getboolean("run", "branch"), True)

    def test_coverage_config_limits_source_to_enforcement_package(self):
        parser = configparser.ConfigParser()
        parser.read(COVERAGE_CONFIG)
        self.assertEqual(parser.get("run", "source"), "scripts/code_linter")

    def test_coverage_config_has_justified_fail_under_threshold(self):
        parser = configparser.ConfigParser()
        parser.read(COVERAGE_CONFIG)
        self.assertEqual(parser.get("report", "fail_under"), COVERAGE_THRESHOLD)
        self.assertIn("93%", COVERAGE_CONFIG.read_text(encoding="utf-8"))
        self.assertIn("fail_under = 90", COVERAGE_CONFIG.read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
