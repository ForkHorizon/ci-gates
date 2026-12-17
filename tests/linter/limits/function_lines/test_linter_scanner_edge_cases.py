"""Tests the scanner on strings, comments, raw strings, ternaries, switch/case and match/case nesting."""

import importlib.util
import sys
import unittest
from pathlib import Path

# Add scripts directory to path to import code-linter.py
SCRIPTS_DIR = Path(__file__).resolve().parents[4] / "scripts"
sys.path.insert(0, str(SCRIPTS_DIR))

spec = importlib.util.spec_from_file_location("linter_checker", SCRIPTS_DIR / "code-linter.py")
linter_checker = importlib.util.module_from_spec(spec)
sys.modules["linter_checker"] = linter_checker
spec.loader.exec_module(linter_checker)


class LinterScannerEdgeCaseTests(unittest.TestCase):
    def test_escaped_quotes_and_braces_in_strings(self):
        swift_code = """
let json = "{\\\"key\\\": \\\"{ val }\\\"; func fake() {}\"}"
func realFunc() {
    let x = 1
}
"""
        lengths = linter_checker.brace_function_lengths(swift_code, "swift")
        self.assertEqual(len(lengths), 1)
        self.assertEqual(
            lengths[0][0],
            "realFunc",
            "Should ignore fake functions and braces inside strings",
        )

    def test_comments_with_shebang_and_docstrings(self):
        code = """#!/usr/bin/env python3
\"\"\"
Multi-line docstring
line 2
line 3
line 4
line 5
line 6
\"\"\"
# comment 1
# comment 2
def foo():
    pass
"""
        issues = linter_checker.check_comment_blocks("test.py", code, "python", 5)
        self.assertEqual(
            len(issues),
            0,
            "Docstrings and shebangs should not count as consecutive # comment blocks",
        )

    def test_comments_interspersed_with_blank_lines(self):
        code = """
# Line 1
# Line 2
# Line 3

# Line 4
# Line 5
# Line 6
"""
        issues = linter_checker.check_comment_blocks("test.py", code, "python", 5)
        self.assertEqual(
            len(issues),
            1,
            "Blank lines must not let adjacent comment blocks evade the limit",
        )

    def test_multiline_raw_string_literals(self):
        code = """
def test_fn():
    sql = \"\"\"
    class FakeClass:
        def fake_method():
            pass
    # comment 1
    # comment 2
    # comment 3
    # comment 4
    # comment 5
    # comment 6
    \"\"\"
"""
        issues = linter_checker.check_types_per_file("test.py", code, "python", 2)
        self.assertEqual(
            len(issues),
            0,
            "Class inside string literal should not be counted as top-level type",
        )

    def test_deep_nested_control_flow_with_ternaries(self):
        cs_code = """
void Test() {
    if (a ? b : c) {
        for (int i = 0; i < 10; i++) {
            if (i > 5) {
                while (true) {
                    if (ok) {
                        break;
                    }
                }
            }
        }
    }
}
"""
        issues = linter_checker.check_nesting_depth("Test.cs", cs_code, "csharp", 4)
        self.assertGreater(len(issues), 0, "Should flag nesting depth exceeding 4")

    def test_switch_case_sibling_nesting_depth(self):
        swift_code = """
func check(val: Int) {
    switch val {
    case 1: print(1)
    case 2: print(2)
    case 3: print(3)
    case 4: print(4)
    case 5: print(5)
    default: break
    }
}
"""
        issues = linter_checker.check_nesting_depth("check.swift", swift_code, "swift", 4)
        self.assertEqual(len(issues), 0, "Sibling cases should not accumulate nesting depth")

    def test_python_match_case_nesting(self):
        code = """
def parse(data):
    match data:
        case {"type": "A"}:
            if True:
                for x in range(5):
                    if x > 2:
                        while x < 4:
                            print(x)
"""
        issues = linter_checker.check_nesting_depth("parse.py", code, "python", 4)
        self.assertGreater(len(issues), 0, "Python match/case blocks should count toward nesting depth")


if __name__ == "__main__":
    unittest.main()
