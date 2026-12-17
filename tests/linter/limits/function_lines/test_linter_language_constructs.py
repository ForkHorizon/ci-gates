"""Tests function and type detection on language-specific constructs (signatures, closures, impl blocks, attributes)."""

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


class LinterLanguageConstructTests(unittest.TestCase):
    def test_multiline_generic_function_signature_parameters(self):
        swift_code = """
func process<T: Equatable, U: Collection>(
    a: T,
    b: U,
    c: [String: Any],
    d: (Int) -> Void,
    e: Double,
    f: String
) {
    print(a)
}
"""
        lengths = linter_checker.brace_function_lengths(swift_code, "swift")
        self.assertEqual(len(lengths), 1)
        _name, _start, _length, pcount = lengths[0]
        self.assertEqual(
            pcount,
            6,
            "Should accurately count 6 parameters across multi-line signature",
        )

    def test_python_async_decorators_varargs_kwargs(self):
        code = """
@decorator(a=1, b=2)
async def complex_fn(a, b, *args, c=1, d=2, **kwargs):
    pass
"""
        lengths = linter_checker.python_function_lengths(code)
        self.assertEqual(len(lengths), 1)
        self.assertEqual(
            lengths[0][3],
            6,
            "Should count positional, kwonly, varargs and kwargs (total 6)",
        )

    def test_multiple_nested_and_inner_types(self):
        swift_code = """
class Outer {
    class Inner1 {}
    struct Inner2 {}
    enum Inner3 {}
}
"""
        issues = linter_checker.check_types_per_file("Types.swift", swift_code, "swift", 1)
        self.assertEqual(
            len(issues),
            0,
            "Types nested inside Outer are one unit of reading, not four",
        )

    def test_swift_backticked_identifiers_and_initializers(self):
        swift_code = """
func `default`(a: Int, b: Int) {}
init(a: Int, b: Int, c: Int, d: Int, e: Int, f: Int) {}
"""
        lengths = linter_checker.brace_function_lengths(swift_code, "swift")
        names = [item[0] for item in lengths]
        self.assertIn("default", names)
        self.assertIn("init", names)

    def test_python_type_hints_with_nested_subscription_commas(self):
        code = """
from typing import Callable, Dict, Any

def handler(cb: Callable[[int, str, Dict[str, Any]], bool], data: dict):
    pass
"""
        lengths = linter_checker.python_function_lengths(code)
        self.assertEqual(len(lengths), 1)
        self.assertEqual(
            lengths[0][3],
            2,
            "Should count 2 params despite commas in Callable[[...]] type hint",
        )

    def test_go_function_signature_with_multiple_return_values(self):
        go_code = """
func Compute(a, b, c int, d string, e float64, f bool) (res1 int, res2 string, err error) {
    return
}
"""
        lengths = linter_checker.brace_function_lengths(go_code, "go")
        self.assertEqual(len(lengths), 1)
        self.assertEqual(
            lengths[0][3],
            6,
            "Should count 6 input parameters and ignore return parameter list",
        )

    def test_rust_impl_blocks_and_trait_definitions(self):
        rust_code = """
struct MyStruct;
trait MyTrait {}
impl MyTrait for MyStruct {}
"""
        issues = linter_checker.check_types_per_file("lib.rs", rust_code, "rust", 2)
        self.assertEqual(
            len(issues),
            0,
            "Should count struct and trait (2) and not count impl as type definition",
        )

    def test_csharp_attributes_and_generic_return_types(self):
        cs_code = """
[HttpGet]
[ProducesResponseType(typeof(List<Item>), 200)]
public async Task<List<Item>> GetItems(int a, int b, int c, int d, int e, int f) {
    return null;
}
"""
        lengths = linter_checker.brace_function_lengths(cs_code, "csharp")
        self.assertEqual(len(lengths), 1)
        self.assertEqual(
            lengths[0][3],
            6,
            "Attributes and generic return types should not disrupt parameter counting",
        )

    def test_single_line_expression_functions(self):
        kt_code = """fun add(a: Int, b: Int) = a + b"""
        lengths = linter_checker.brace_function_lengths(kt_code, "kotlin")
        self.assertEqual(len(lengths), 1)
        self.assertEqual(lengths[0][2], 1, "Single line function should be reported as length 1")

    def test_closures_and_lambdas_inside_functions(self):
        swift_code = """
func calculate() {
    let items = [1, 2, 3]
    items.map { x in x * 2 }
    items.filter { y in y > 1 }
}
"""
        lengths = linter_checker.brace_function_lengths(swift_code, "swift")
        self.assertEqual(
            lengths,
            [
                ("<anonymous>", 4, 1, 1),
                ("<anonymous>", 5, 1, 1),
                ("calculate", 2, 5, 0),
            ],
        )


if __name__ == "__main__":
    unittest.main()
