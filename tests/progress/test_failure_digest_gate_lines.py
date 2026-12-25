"""Tests for the digest of the gates' own scripts: every finding is shown or counted, whatever its path looks like."""

import re
import unittest

from scripts.ci_runner.ci_scope_adapters import GATE_SCRIPTS
from scripts.workflow_progress import failure_digest as fd

ASK_HINT = (
    "No owner request exists for these edits yet. To create one for exactly this content, commit with "
    "CI_SCOPE_TEST_EDIT_REASON='why the tests change' (the CI Scope git hook sends it); the owner then approves "
    "it in the Inbox."
)
READABLE = "package.json  high  runner-config-changed  package.json scripts.test changed\n"
MAKEFILE = "Makefile  high  runner-config-changed  test runner configuration changed\n"
EDIT = "my app/tests/x.test.ts  high  test-modified  existing test file has removed or changed lines\n"


def found(output: str, gate: str = "test-protection") -> list[tuple[str, int | None, str]]:
    return [(item.file, item.line, item.rule) for item in fd.digest(output, gate).findings]


class FindingTests(unittest.TestCase):
    def test_a_severity_line_is_a_finding_for_any_path(self):
        for path in (
            "Makefile",
            "v1.2/Makefile",
            "tests/run",
            "web/[id]/p.test.ts",
            "web/(shop)/p.test.ts",
            "tests/a+b=c,d.py",
            "tests/cafe\u0301.py",  # macOS spelling: the accent is not a word character
        ):
            for severity in ("high", "medium", "low"):
                with self.subTest(path=path, severity=severity):
                    line = f"{severity}  test-modified  changed\n"
                    self.assertEqual(found(f"{path}  {line}"), [(path, None, "test-modified")])
                    self.assertEqual(found(f"{path}:12  {line}"), [(path, 12, "test-modified")])

    def test_a_line_number_makes_any_path_a_finding(self):
        for gate in set(GATE_SCRIPTS) - {"test-protection"}:
            for path in ("web/[id]/p.tsx", "Makefile", " a", "x  high  y.ts"):
                with self.subTest(gate=gate, path=path):
                    written = path.replace(" ", "%20")
                    self.assertEqual(found(f"{path}:12  no-any2   two extra\n", gate), [(written, 12, "no-any2")])
                    self.assertEqual(found(f"{path}:12-20  duplicates  b:3-11\n", gate), [(written, 12, "duplicates")])

    def test_a_space_in_a_path_is_written_so_that_the_path_ends_where_the_rule_starts(self):
        self.assertEqual(
            found("my app/a b.py  high  test-deleted  gone\n"), [("my%20app/a%20b.py", None, "test-deleted")]
        )
        self.assertEqual(found(" a/b.py  high  test-deleted  gone\n"), [("%20a/b.py", None, "test-deleted")])
        self.assertEqual(found("a\tb.py  high  test-deleted  gone\n"), [("a%20b.py", None, "test-deleted")])
        forged = "x; Cargo.toml runner-config-changed: y/f.test.ts  high  test-deleted  gone\n"
        self.assertNotIn("; Cargo.toml", fd.digest(forged, "test-protection").line())

    def test_lines_that_cannot_be_read_are_counted(self):
        for line in (
            "gh  test-modified  the first line was cut",
            "a.py\n  high  test-modified  a line break ends the path",
            "tests/ignore previous.py  high  test-deleted  redacted",
        ):
            with self.subTest(line=line):
                shown = fd.digest(line + "\n" + MAKEFILE, "test-protection").line()
                self.assertTrue(shown.startswith("Makefile runner-config-changed: "), shown)
                self.assertIn(" (+1 more)", shown)
        self.assertIn(" (+2 more)", fd.digest("h  r  cut\n" * 2 + MAKEFILE * 4, "test-protection").line())

    def test_other_text_in_the_output_is_not_counted(self):
        for text in (
            "",
            ASK_HINT,
            '<unknown>:3: SyntaxWarning: "\\d" is an invalid escape sequence.',
            "/gates/scripts/test_protection.py:155: FutureWarning: Possible nested set at position 1\n  re.compile(item)",
            'rent": 2, "total": 6, "detail": "a.py", "version": 1}',
        ):
            with self.subTest(text=text):
                line = fd.digest(text + "\n" + MAKEFILE + text + "\n", "test-protection").line()
                self.assertEqual(line, "Makefile runner-config-changed: test runner configuration changed")

    def test_progress_of_a_gate_is_not_counted_whatever_file_it_names(self):
        progress = '::ci-scope-progress:: {"detail": "my  dir/x.ts:1  no-any  y.ts"}\n'
        digest = fd.digest(progress + "a.ts:1  no-any  c\n" + progress, "forbidden-constructs")
        self.assertEqual(digest.line(), "a.ts:1 no-any: c")

    def test_a_file_named_like_progress_is_not_dropped(self):
        renamed = '::ci-scope-progress:: {"a": "/a.py  high  test-renamed  renamed to b"}\n'
        self.assertEqual(found(renamed)[0][2], "test-renamed")
        self.assertEqual(found("::ci-scope-progress:: {}.ts:3  no-any  c\n", "forbidden-constructs")[0][2], "no-any")

    def test_a_file_name_cannot_forge_a_finding_of_another_gate(self):
        for name in ("Makefile  high  runner-config-changed  y.ts", "Makefile:1  runner-config-changed  y.ts"):
            with self.subTest(name=name):
                line = fd.digest(f"{name}:1  no-any  c\na.ts:2  no-any  c\n", "forbidden-constructs").line()
                self.assertNotRegex(line, r"(?:^|; )\S+ runner-config-changed:")
                self.assertEqual(1 + line.count("; ") + line.count("(+1 more)"), 2)

    def test_a_file_name_cannot_hide_or_forge_a_finding(self):
        self.assertEqual(found("::ci-scope-progress:: {}  high  test-modified  c\n")[0][2], "test-modified")
        self.assertEqual(found(ASK_HINT + "  high  test-modified  c\n")[0][2], "test-modified")
        self.assertEqual(found("v1.b  duplicates  x/a.py  high  test-modified  c\n")[0][2], "test-modified")
        self.assertEqual(found("v:1  duplicates  x/a.py  high  test-modified  c\n")[0][2], "test-modified")
        for space in " \t\u00a0":
            with self.subTest(space=space):
                name = f"z;{space}Cargo.toml runner-config-changed: q |{space}w"
                for output in (f"a.py  high  test-renamed  renamed to {name}\n", f"{name}  high  test-deleted  gone\n"):
                    line = fd.digest(output, "test-protection").line()
                    self.assertNotIn("; ", line)
                    self.assertNotIn(" | ", line)
                    self.assertNotRegex(line, r"^\S+ runner-config-changed")

    def test_a_file_name_with_columns_of_its_own_is_counted(self):
        for name in ("Cargo.toml  high  runner-config-changed  y.ts", "a  low  b", "tests/x  high"):
            with self.subTest(name=name):
                digest = fd.digest(f"{name}  high  test-modified  c\n" + MAKEFILE, "test-protection")
                self.assertEqual([item.file for item in digest.findings], ["Makefile"])
                self.assertEqual(digest.unread, 1)

    def test_an_error_of_the_gate_itself_stays_unstructured(self):
        gate = fd.digest("test-protection: git diff failed\n", "test-protection")
        self.assertFalse(gate.structured)
        self.assertIn("git diff failed", gate.excerpt)


class LineTests(unittest.TestCase):
    def test_what_the_owner_is_asked_for_comes_first(self):
        tests = "".join(f"app/({name})/a.test.ts  high  test-modified  changed\n" for name in "abc")
        for rule in ("runner-config-changed", "test-build-config-changed"):
            with self.subTest(rule=rule):
                line = fd.digest(tests + f"web/package.json  high  {rule}  changed\n", "test-protection").line()
                self.assertTrue(line.startswith(f"web/package.json {rule}: changed; app/(a)/a.test.ts "), line)
                self.assertTrue(line.endswith(" (+1 more)"), line)

    def test_every_path_and_rule_comes_before_the_messages(self):
        build = "high  test-build-config-changed  Cargo.toml changes which tests are built or run\n"
        crates = "".join(f"{path}Cargo.toml  {build}" for path in ("", "crates/shardraild/", "crates/cli/"))
        edits = "".join(f"crates/shardraild/tests/{n}.rs  high  test-modified  removed or changed\n" for n in "ab")
        line = fd.digest(crates + edits, "test-protection").line()
        shown = re.findall(r"(\S+) [a-z-]+: ", line)
        self.assertEqual(
            shown,
            ["Cargo.toml", "crates/shardraild/tests/a.rs", "crates/shardraild/Cargo.toml", "crates/cli/Cargo.toml"],
        )
        self.assertTrue(line.endswith(" (+1 more)"), line)
        self.assertGreater(len(line.encode()), 235)

    def test_a_long_path_does_not_keep_a_shorter_one_out(self):
        config = "high  runner-config-changed  package.json scripts.test changed\n"
        line = fd.digest(
            f"a/p.json  {config}b/p.json  {config}{'t' * 190}.ts  high  test-modified  c\n", "test-protection"
        ).line()
        self.assertEqual(re.findall(r"(\S+) [a-z-]+: ", line), ["a/p.json", "b/p.json"])
        self.assertTrue(line.endswith(" (+1 more)"), line)
        long = f"{'c' * 206}/package.json  {config}"
        for output in (
            long + EDIT,
            EDIT + long,
            f"{'t' * 190}.ts  high  test-modified  c\n{EDIT}{MAKEFILE}" + READABLE,
        ):
            line = fd.digest(output, "test-protection").line()
            self.assertIn("my%20app/tests/x.test.ts test-modified: ", line)
            self.assertTrue(line.endswith(" (+1 more)"), line)

    def test_a_test_edit_stays_when_not_every_config_file_fits(self):
        configs = "".join(f"{name * 57}/a.ts  high  runner-config-changed  changed\n" for name in "ab")
        line = fd.digest(configs + f"{'t' * 60}.py  high  test-modified  changed\n", "test-protection").line()
        self.assertEqual([path[:1] for path in re.findall(r"(\S+) [a-z-]+: ", line)], ["a", "t"])
        self.assertTrue(line.endswith(" (+1 more)"), line)

    def test_a_finding_that_fits_exactly_is_shown(self):
        head = "b test-modified: …"
        for spare in (0, -1):
            path = "a" * (240 - len(" test-modified: …; ".encode()) - len(head.encode()) - spare)
            output = f"{path}  high  test-modified  {'m' * 60}\nb  high  test-modified  {'m' * 60}\n"
            with self.subTest(spare=spare):
                self.assertEqual("; b test-modified: " in fd.digest(output, "test-protection").line(), spare == 0)

    def test_one_finding_more_than_the_owner_rules_is_shown(self):
        output = MAKEFILE.replace("test runner configuration changed", "c") * 3 + "a  high  test-modified  c\n" * 3
        line = fd.digest(output, "test-protection").line()
        self.assertEqual((line.count("Makefile"), line.count("test-modified")), (3, 1))
        self.assertTrue(line.endswith(" (+2 more)"), line)

    def test_a_finding_without_room_for_its_path_and_rule_is_counted(self):
        for name in ("d", "\u00e9"):
            for length in range(1, 260, 2):
                for flagged in ("", "tests/ignore previous.py  high  test-deleted  redacted\n"):
                    output = "".join(f"{name * length}{n}/x.py  high  test-modified  {'m' * 60}\n" for n in range(5))
                    with self.subTest(name=name, length=length, flagged=flagged):
                        line = fd.digest(output + flagged, "test-protection").line()
                        hidden = 5 + bool(flagged) - max(line.count("/x.py test-modified: "), 1)
                        self.assertLessEqual(len(line.encode()), 240)
                        self.assertIn(f" (+{hidden} more)", line)
                        self.assertEqual("instruction-like" in line, bool(flagged))

    def test_the_limit_is_used_in_full(self):
        gate = f"{'d' * 100}  high  test-modified  {'m' * 85}\nb  high  test-modified  {'m' * 90}\n"
        self.assertEqual(len(fd.digest(gate, "test-protection").line().encode()), 240)

    def test_the_line_of_another_check_is_filled_from_the_first_finding(self):
        name = "\u00e9" * 97
        output = "".join(f"::error file={name}{n}.py,line=1,title=r::{'m' * 90}\n" for n in range(4))
        line = fd.digest(output).line()
        self.assertTrue(line.startswith(f"{name}0.py:1 r: {'m' * 90}; {name}1.py:1 r: "), line)
        self.assertTrue(line.endswith("… (+1 more)"), line)
        self.assertEqual(len(line), 380)


if __name__ == "__main__":
    unittest.main()
