"""`python -m ci_scope_unittest_list <unittest arguments>`: how many tests `python -m unittest <arguments>` would run.

Loads the tests exactly as unittest does (same argument parsing and discovery), then prints the count instead of
running them. step_listing runs it in place of `-m unittest` to learn a step's total before the step runs.
"""

import sys
import unittest


class _CountingRunner:
    """A test runner that runs nothing: it prints how many tests it was handed."""

    def __init__(self, *_args: object, **_options: object) -> None:
        pass

    def run(self, test: unittest.TestSuite) -> unittest.TestResult:
        print(f"{test.countTestCases()} tests listed", flush=True)
        return unittest.TestResult()


if __name__ == "__main__":
    unittest.main(module=None, argv=["python -m unittest", *sys.argv[1:]], testRunner=_CountingRunner, exit=False)
