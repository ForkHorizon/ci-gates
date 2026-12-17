"""Tests the structural limits (nesting, parameters, comments, types per file), per-language overrides and ignore globs."""

import importlib.util
import sys
import tempfile
import unittest
from pathlib import Path

# Add scripts directory to path to import code-linter.py
SCRIPTS_DIR = Path(__file__).resolve().parents[4] / "scripts"
sys.path.insert(0, str(SCRIPTS_DIR))

spec = importlib.util.spec_from_file_location("linter_checker", SCRIPTS_DIR / "code-linter.py")
linter_checker = importlib.util.module_from_spec(spec)
sys.modules["linter_checker"] = linter_checker
spec.loader.exec_module(linter_checker)


class LinterStructuralLimitsTests(unittest.TestCase):
    def test_nesting_depth_pass(self):
        code = """
def valid_nesting():
    if True:
        for i in range(10):
            if i > 5:
                print(i)
"""
        issues = linter_checker.check_nesting_depth("test.py", code, "python", 4)
        self.assertEqual(len(issues), 0, "Should pass when nesting depth is <= 4")

    def test_nesting_depth_fail(self):
        code = """
def deep_nesting():
    if True:
        for i in range(10):
            if i > 5:
                while i < 8:
                    if i == 7:
                        print(i)
"""
        issues = linter_checker.check_nesting_depth("test.py", code, "python", 4)
        self.assertGreater(len(issues), 0, "Should fail when nesting depth exceeds 4")
        self.assertEqual(issues[0].kind, "nesting_depth")

    def test_max_parameters_pass(self):
        code = """
def calculate(a, b, c, d, e):
    return a + b + c + d + e
"""
        lengths = linter_checker.python_function_lengths(code)
        self.assertEqual(len(lengths), 1)
        _name, _start, _length, pcount = lengths[0]
        self.assertEqual(pcount, 5)
        self.assertLessEqual(pcount, 5, "Should pass when parameters <= 5")

    def test_max_parameters_fail(self):
        code = """
def calculate_too_many(a, b, c, d, e, f):
    return a + b + c + d + e + f
"""
        lengths = linter_checker.python_function_lengths(code)
        self.assertEqual(len(lengths), 1)
        _name, _start, _length, pcount = lengths[0]
        self.assertEqual(pcount, 6)
        self.assertGreater(pcount, 5, "Should fail when parameters > 5")

    def test_comment_block_pass(self):
        code = """
# Line 1 comment
# Line 2 comment
# Line 3 comment
def foo():
    pass
"""
        issues = linter_checker.check_comment_blocks("test.py", code, "python", 5)
        self.assertEqual(len(issues), 0, "Should pass when consecutive comments <= 5")

    def test_comment_block_fail(self):
        code = """
# Line 1 comment
# Line 2 comment
# Line 3 comment
# Line 4 comment
# Line 5 comment
# Line 6 comment
def foo():
    pass
"""
        issues = linter_checker.check_comment_blocks("test.py", code, "python", 5)
        self.assertEqual(len(issues), 1, "Should fail when consecutive comments > 5")
        self.assertEqual(issues[0].kind, "comment_block")

    def test_types_per_file_pass(self):
        code = """
class First:
    pass

class Second:
    pass
"""
        issues = linter_checker.check_types_per_file("test.py", code, "python", 2)
        self.assertEqual(len(issues), 0, "Should pass when types <= 2")

    def test_types_per_file_fail(self):
        code = """
class First:
    pass

class Second:
    pass

class Third:
    pass
"""
        issues = linter_checker.check_types_per_file("test.py", code, "python", 2)
        self.assertEqual(len(issues), 1, "Should fail when types > 2")
        self.assertEqual(issues[0].kind, "types_per_file")

    def test_full_file_all_six_rules_stress_test(self):
        python_code = """
# Comment 1
# Comment 2
# Comment 3
# Comment 4
# Comment 5
# Comment 6

class Type1:
    pass

class Type2:
    pass

class Type3:
    def overloaded_method(p1, p2, p3, p4, p5, p6):
        if True:
            for i in range(1):
                if i == 0:
                    while i < 1:
                        if i == 0:
                            print(i)
"""
        config = {
            "max_file_lines": 10,
            "max_function_lines": 5,
            "max_nesting_depth": 4,
            "max_parameters": 5,
            "max_comment_lines": 5,
            "max_types_per_file": 2,
        }
        with tempfile.TemporaryDirectory() as directory:
            mock_root = Path(directory)
            source = mock_root / "StressTest.py"
            source.write_text(python_code, encoding="utf-8")
            issues = linter_checker.check_paths(mock_root, [source], config)

        issue_kinds = {issue.kind for issue in issues}
        self.assertIn("file_length", issue_kinds)
        self.assertIn("function_length", issue_kinds)
        self.assertIn("max_parameters", issue_kinds)
        self.assertIn("nesting_depth", issue_kinds)
        self.assertIn("comment_block", issue_kinds)
        self.assertIn("types_per_file", issue_kinds)

    def test_language_overrides_config(self):
        config = {
            "max_file_lines": 300,
            "max_function_lines": 50,
            "language_overrides": {"swift": {"max_function_lines": 10}},
        }
        swift_limits = linter_checker.limits_for_language(config, "swift")
        py_limits = linter_checker.limits_for_language(config, "python")
        self.assertEqual(swift_limits["max_function_lines"], 10)
        self.assertEqual(py_limits["max_function_lines"], 50)

    def test_glob_pattern_ignore_matcher(self):
        ignore_patterns = ["DerivedData", "*.gen.swift", "**/vendor/*"]
        self.assertTrue(linter_checker.should_ignore("App/DerivedData/Build/Cache.swift", ignore_patterns))
        self.assertTrue(linter_checker.should_ignore("App/Sources/Model.gen.swift", ignore_patterns))
        self.assertFalse(linter_checker.should_ignore("App/Sources/Model.swift", ignore_patterns))


if __name__ == "__main__":
    unittest.main()
