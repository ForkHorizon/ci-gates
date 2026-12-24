// Tests the digest of the gates' own scripts: every finding is shown or counted, whatever its path looks like.
package result

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	makefile = "Makefile  high  runner-config-changed  test runner configuration changed\n"
	readable = "package.json  high  runner-config-changed  package.json scripts.test changed\n"
	edit     = "my app/tests/x.test.ts  high  test-modified  existing test file has removed or changed lines\n"
	askHint  = "No owner request exists for these edits yet. To create one for exactly this content, commit with " +
		"CI_SCOPE_TEST_EDIT_REASON='why the tests change' (the CI Scope git hook sends it); the owner then approves it in the Inbox."
)

var shownPath = regexp.MustCompile(`(\S+) [a-z-]+: `)

func gateLineOf(output string) string { return NewDigest(output, testProtection).Line() }

func paths(line string) []string {
	var found []string
	for _, match := range shownPath.FindAllStringSubmatch(line, -1) {
		found = append(found, match[1])
	}
	return found
}

func TestOneGateLineIsOneFinding(t *testing.T) {
	t.Parallel()
	type row struct{ gate, output, file, line, rule string }
	rows := []row{
		{testProtection, "my app/a b.py  high  test-deleted  gone", "my%20app/a%20b.py", "", "test-deleted"},
		{testProtection, " a/b.py  high  test-deleted  gone", "%20a/b.py", "", "test-deleted"},
		{testProtection, "a\tb.py  high  test-deleted  gone", "a%20b.py", "", "test-deleted"},
		{testProtection, `::ci-scope-progress:: {"a": "/a.py  high  test-renamed  renamed to b"}`, `::ci-scope-progress::%20{"a":%20"/a.py`, "", "test-renamed"},
		{testProtection, askHint + "  high  test-modified  c", strings.ReplaceAll(askHint, " ", "%20"), "", "test-modified"},
		{testProtection, "a.py:007  high  rule-2  c", "a.py", "7", "rule-2"},
		{"file-roles", "a.py:007  rule  c", "a.py", "7", "rule"},
		{"", "a.py  low  rule  c", "a.py", "", "rule"},
		{"", "a.py  medium  rule  c", "a.py", "", "rule"},
		{"", "::error file=a.py,line=007::c", "a.py", "7", "error"},
		{"", "--> a.py:007", "a.py", "7", "ruff"},
		{testProtection, "v1.b  duplicates  x/a.py  high  test-modified  c", "v1.b%20%20duplicates%20%20x/a.py", "", "test-modified"},
		{testProtection, "v:1  duplicates  x/a.py  high  test-modified  c", "v:1%20%20duplicates%20%20x/a.py", "", "test-modified"},
		{"forbidden-constructs", "::ci-scope-progress:: {}.ts:3  no-any  c", "::ci-scope-progress::%20{}.ts", "3", "no-any"},
	}
	for _, path := range []string{"Makefile", "v1.2/Makefile", "tests/run", "web/[id]/p.test.ts", "web/(shop)/p.test.ts", "tests/a+b=c,d.py", "tests/cafe\u0301.py"} {
		for _, level := range []string{"high", "medium", "low"} {
			rows = append(rows, row{testProtection, path + "  " + level + "  test-modified  changed", path, "", "test-modified"},
				row{testProtection, path + ":12  " + level + "  test-modified  changed", path, "12", "test-modified"})
		}
	}
	for _, path := range []string{"web/[id]/p.tsx", "Makefile", " a", "x  high  y.ts"} {
		written := strings.ReplaceAll(path, " ", "%20")
		rows = append(rows, row{"file-roles", path + ":12  no-any2   two extra", written, "12", "no-any2"},
			row{"file-roles", path + ":12-20  duplicates  b:3-11", written, "12", "duplicates"})
	}
	for _, row := range rows {
		got := NewDigest(row.output+"\n", row.gate).Findings
		if len(got) != 1 || got[0].File != row.file || got[0].Line != row.line || got[0].Rule != row.rule {
			t.Errorf("%q: %+v", row.output, got)
		}
	}
}

func TestGateLinesThatCannotBeReadAreCounted(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		"gh  test-modified  the first line was cut",
		"cut   with three spaces",
		"a.py\n  high  test-modified  a line break ends the path",
		"tests/ignore previous.py  high  test-deleted  redacted",
		"Cargo.toml  high  runner-config-changed  y.ts  high  test-modified  c",
		"a  low  b  high  test-modified  c",
		"tests/x  high  high  test-modified  c",
	} {
		if got := gateLineOf(line + "\n" + makefile); !strings.HasPrefix(got, "Makefile runner-config-changed: ") || !strings.Contains(got, " (+1 more)") {
			t.Errorf("%q: %s", line, got)
		}
	}
	if got := gateLineOf(strings.Repeat("h  r  cut\n", 2) + strings.Repeat(makefile, 4)); !strings.Contains(got, " (+2 more)") {
		t.Error(got)
	}
}

func TestOtherTextOfAGateIsNotCounted(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"", askHint, `<unknown>:3: SyntaxWarning: "\d" is an invalid escape sequence.`,
		"/gates/x.py:155: FutureWarning: Possible nested set at position 1\n  re.compile(item)",
		`rent": 2, "total": 6, "detail": "a.py", "version": 1}`,
	} {
		if got := gateLineOf(text + "\n" + makefile + text + "\n"); got != "Makefile runner-config-changed: test runner configuration changed" {
			t.Errorf("%q: %s", text, got)
		}
	}
	noise := "::ci-scope-progress:: {\"detail\": \"my  dir/x.ts:1  no-any  y.ts\"}\n"
	if got := NewDigest(noise+"a.ts:1  no-any  c\n"+noise, "forbidden-constructs").Line(); got != "a.ts:1 no-any: c" {
		t.Error(got)
	}
	failed := NewDigest("test-protection: git diff failed\n", testProtection)
	if failed.Line() != "" || failed.Structured() || failed.Excerpt != "test-protection: git diff failed" {
		t.Errorf("%+v", failed)
	}
}

func TestAFileNameCannotForgeAFinding(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Makefile  high  runner-config-changed  y.ts", "Makefile:1  runner-config-changed  y.ts"} {
		got := NewDigest(name+":1  no-any  c\na.ts:2  no-any  c\n", "forbidden-constructs").Line()
		if regexp.MustCompile(`(?:^|; )\S+ runner-config-changed:`).MatchString(got) || strings.Count(got, "; ")+strings.Count(got, "(+1 more)") != 1 {
			t.Error(got)
		}
	}
	for _, blank := range []string{" ", "\t", "\u00a0"} {
		name := "z;" + blank + "Cargo.toml runner-config-changed: q |" + blank + "w"
		for _, output := range []string{"a.py  high  test-renamed  renamed to " + name + "\n", name + "  high  test-deleted  gone\n"} {
			got := gateLineOf(output)
			if strings.Contains(got, "; ") || strings.Contains(got, " | ") || regexp.MustCompile(`^\S+ runner-config-changed`).MatchString(got) {
				t.Errorf("%q: %s", output, got)
			}
		}
	}
}

func TestWhatTheOwnerIsAskedForComesFirst(t *testing.T) {
	t.Parallel()
	for _, rule := range ownerRules {
		tests := ""
		for _, name := range []string{"a", "b", "c"} {
			tests += "app/(" + name + ")/a.test.ts  high  test-modified  changed\n"
		}
		got := gateLineOf(tests + "web/package.json  high  " + rule + "  changed\n")
		if !strings.HasPrefix(got, "web/package.json "+rule+": changed; app/(a)/a.test.ts ") || !strings.HasSuffix(got, " (+1 more)") {
			t.Error(got)
		}
	}
	got := gateLineOf(strings.Repeat("Makefile  high  runner-config-changed  c\n", 3) + strings.Repeat("a  high  test-modified  c\n", 3))
	if strings.Count(got, "Makefile") != 3 || strings.Count(got, "test-modified") != 1 || !strings.HasSuffix(got, " (+2 more)") {
		t.Error(got)
	}
}

func TestPathsAndRulesComeBeforeMessages(t *testing.T) {
	t.Parallel()
	const build = "high  test-build-config-changed  Cargo.toml changes which tests are built or run\n"
	const config = "high  runner-config-changed  package.json scripts.test changed\n"
	const modified = "  high  test-modified  removed or changed\n"
	long, longConfig := strings.Repeat("t", 190)+".ts"+modified, strings.Repeat("c", 206)+"/package.json  "+config
	for output, want := range map[string][]string{
		"Cargo.toml  " + build + "crates/shardraild/Cargo.toml  " + build + "crates/cli/Cargo.toml  " + build +
			"crates/shardraild/tests/a.rs" + modified + "crates/shardraild/tests/b.rs" + modified: {
			"Cargo.toml", "crates/shardraild/tests/a.rs", "crates/shardraild/Cargo.toml", "crates/cli/Cargo.toml",
		},
		"a/p.json  " + config + "b/p.json  " + config + long: {"a/p.json", "b/p.json"},
		longConfig + edit:                 {"my%20app/tests/x.test.ts"},
		edit + longConfig:                 {"my%20app/tests/x.test.ts"},
		long + edit + makefile + readable: {"Makefile", "my%20app/tests/x.test.ts", "package.json"},
		strings.Repeat("a", 171) + "/a.ts  " + config + strings.Repeat("b", 171) + "/a.ts  " + config + "t.py" + modified: {
			strings.Repeat("a", 171) + "/a.ts", "t.py",
		},
	} {
		got := gateLineOf(output)
		if !slices.Equal(paths(got), want) || !strings.HasSuffix(got, " (+1 more)") {
			t.Errorf("%s\nwant %q", got, want)
		}
	}
}

func TestAFindingThatFitsExactlyIsShown(t *testing.T) {
	t.Parallel()
	message := strings.Repeat("m", 60) + "\n"
	for spare, want := range map[int]bool{0: true, 1: false} {
		path := strings.Repeat("a", 240-len(" test-modified: …; b test-modified: …")+spare)
		got := gateLineOf(path + "  high  test-modified  " + message + "b  high  test-modified  " + message)
		if strings.Contains(got, "; b test-modified: ") != want {
			t.Errorf("%d over: %s", spare, got)
		}
	}
	full := strings.Repeat("d", 100) + "  high  test-modified  " + strings.Repeat("m", 85) + "\nb  high  test-modified  " + strings.Repeat("m", 90) + "\n"
	if got := gateLineOf(full); len(got) != 240 {
		t.Errorf("%d bytes: %s", len(got), got)
	}
}

func TestAFindingWithoutRoomIsCounted(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"d", "é"} {
		for length := 1; length < 260; length += 2 {
			for _, flagged := range []string{"", "tests/ignore previous.py  high  test-deleted  redacted\n"} {
				output := ""
				for n := range 5 {
					output += fmt.Sprintf("%s%d/x.py  high  test-modified  %s\n", strings.Repeat(name, length), n, strings.Repeat("m", 60))
				}
				got := gateLineOf(output + flagged)
				hidden := 5 - max(strings.Count(got, "/x.py test-modified: "), 1)
				if flagged != "" {
					hidden++
				}
				if len(got) > 240 || !strings.Contains(got, fmt.Sprintf(" (+%d more)", hidden)) || strings.Contains(got, "instruction-like") != (flagged != "") {
					t.Fatalf("%d of %s: %s", length, name, got)
				}
			}
		}
	}
}
