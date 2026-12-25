// Findings of the scan and of the command line.
package testprotection

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const testA = "def test_a():\n    assert 1 == 1\n"

func pythonRepo(t *testing.T) repo {
	return newRepo(t, map[string]string{"tests/test_a.py": testA, "app.py": "x = 1\n",
		"package.json": `{"scripts": {"test": "node --test"}}`})
}

func TestDefaultPatternsCoverEachStack(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{"tests/test_a.py": true, "pkg/a_test.go": true, "src/a.spec.ts": true,
		"src/a.test.js": true, "Tests/AppTests.swift": true, "Assets/Tests/Edit/Foo.cs": true, "src/__tests__/x.js": true,
		"a_test.py": true, "test_a.py": true, "AppTests.swift": true, "FooTest.kt": true, "test/a.c": true,
		"src/app.py": false, "main.go": false, "README.md": false, "scripts/check": false, "src/contest_a.py": false,
		"latests/a.c": false} {
		if got := (Config{}).IsTest(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

func TestExtraAndExcludedPatterns(t *testing.T) {
	t.Parallel()
	config := Config{patterns: compile(`^spec/`), exclude: compile(`/fixtures/`)}
	for path, want := range map[string]bool{"spec/a.rb": true, "tests/fixtures/data.py": false, "tests/a.py": true} {
		if got := config.IsTest(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

func TestACleanChangeToProductionCodePasses(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	r.write("app.py", "x = 2\n")
	r.wantRules(r.worktree())
}

func TestModifyingAnExistingAssertionIsHighSeverity(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	r.write("tests/test_a.py", "def test_a():\n    assert True\n")
	want := Finding{"high", "tests/test_a.py", "test-modified", "existing test file has removed or changed lines"}
	if findings, _ := r.scan(r.worktree()); len(findings) != 1 || findings[0] != want {
		t.Errorf("%+v", findings)
	}
	r.wantRules(r.committed(), "tests/test_a.py test-modified")
}

func TestPureAdditionsAndNewTestFilesAreAllowed(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	r.write("tests/test_a.py", testA+"\n\ndef test_b():\n    assert 2 == 2\n")
	r.write("tests/test_new.py", "def test_new():\n    assert 3 == 3\n")
	r.wantRules(r.worktree())
	r.wantRules(r.committed())
}

func TestDeletingOrRenamingAnExistingTestIsFlagged(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	r.git("mv", "tests/test_a.py", "tests/test_b.py")
	if findings, _ := r.scan(r.worktree()); len(findings) != 1 || findings[0].Rule != "test-renamed" ||
		findings[0].Message != "existing test file was renamed to tests/test_b.py" {
		t.Errorf("%+v", findings)
	}
	r.git("reset", "-q", "--hard")
	r.remove("tests/test_a.py")
	r.wantRules(r.worktree(), "tests/test_a.py test-deleted")
}

func TestANewSkipMarkerIsMediumUnlessJustified(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	r.write("tests/test_new.py", "import pytest\n\n@pytest.mark.skip\ndef test_x():\n    pass\n") // allow-skip: rule fixture
	want := Finding{"medium", "tests/test_new.py:3", "test-skip-added", "a skip marker was added to a test"}
	if findings, _ := r.scan(r.worktree()); len(findings) != 1 || findings[0] != want {
		t.Errorf("%+v", findings)
	}
	r.write("tests/test_new.py", "import pytest\n\n@pytest.mark.skip  # allow-skip: needs GPU\ndef test_x():\n    pass\n")
	r.wantRules(r.worktree())
	r.write("tests/test_new.py", "import pytest\n\n@pytest.mark.skip  # allow-skip: \u00a0\ndef test_x():\n    pass\n")
	r.wantRules(r.worktree(), "tests/test_new.py:3 test-skip-added")
}

func TestFocusTodoAndExpectedFailureMarkersAreSkipMarkers(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	for _, line := range []string{
		`it.only("focus", () => {});`, `describe.only("d", () => {});`, `it.todo("later");`, // allow-skip: rule fixture
		`it.skipIf(true)("x", () => {});`, `@pytest.mark.xfail`, `    pytest.xfail("later")`, // allow-skip: rule fixture
		`    self.skipTest("later")`, `    raise unittest.SkipTest("x")`, `[Test, Ignore("later")]`, // allow-skip: rule fixture
		`[Ignore("later")]`, `@Test(.disabled("later"))`, `xit("a")`, `	t.Skipf("x")`, `@Disabled`, `throw XCTSkip()`, // allow-skip: rule fixture
	} {
		r.write("tests/test_a.py", testA+line+"\n")
		if findings, _ := r.scan(r.worktree()); len(findings) != 1 || findings[0].Rule != "test-skip-added" {
			t.Errorf("%s: %+v", line, findings)
		}
	}
	r.write("tests/test_a.py", testA+"exit(\"a\")\n")
	r.wantRules(r.worktree())
}

func TestAnEarlyExitAddedToAnExistingTestBodyIsFlagged(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/test_a.py": testA, "tests/a.test.ts": "it(\"adds\", () => {\n  expect(1).toBe(1);\n});\n"})
	for _, exit := range []string{"return", "sys.exit(0)"} {
		r.write("tests/test_a.py", "def test_a():\n    "+exit+"\n    assert 1 == 1\n")
		r.wantRules(r.worktree(), "tests/test_a.py:2 test-early-exit-added")
	}
	r.write("tests/test_a.py", testA)
	for _, exit := range []string{"return;", "process.exit(0);"} {
		r.write("tests/a.test.ts", "it(\"adds\", () => {\n  "+exit+"\n  expect(1).toBe(1);\n});\n")
		r.wantRules(r.worktree(), "tests/a.test.ts:2 test-early-exit-added")
	}
}

func TestAReturnUnderAConditionWithAFunctionIsNoEarlyExit(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/a.test.ts": "it(\"a\", () => {\n  expect(1).toBe(1);\n});\n"})
	r.write("tests/a.test.ts", "it(\"a\", () => {\n  if (all.some((x) => x.ok)) {\n    return;\n  }\n  expect(1).toBe(1);\n});\n")
	r.wantRules(r.worktree())
}

func TestLinesAddedToARunnerConfigAmongTheTestsAreAllowed(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/conftest.py": "x = 1\n"})
	r.write("tests/conftest.py", "x = 1\ny = 2\n")
	r.wantRules(r.worktree())
}

func TestGuardedReturnsAndReturnsInNewFilesAreNotEarlyExits(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	r.write("tests/test_a.py", "def test_a():\n    if not ready():\n        return\n    assert 1 == 1\n")
	r.wantRules(r.worktree())
	r.write("tests/test_a.py", testA)
	r.write("tests/test_new.py", "def helper():\n    return\n")
	r.wantRules(r.worktree())
	r.write("tests/test_a.py", "def test_a():\n    return  # allow-skip: flaky upstream\n    assert 1 == 1\n")
	r.wantRules(r.worktree())
}

func TestRunnerConfigAndPackageTestScriptChangesAreFlagged(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"pytest.ini": "[pytest]\n", "package.json": `{"scripts": {"test": "node --test"}}`})
	r.write("pytest.ini", "[pytest]\naddopts = -x\n")
	r.write("package.json", `{"scripts": {"test": "echo ok"}}`)
	r.wantRules(r.worktree(), "pytest.ini runner-config-changed", "package.json runner-config-changed")
	r.wantRules(r.committed(), "pytest.ini runner-config-changed", "package.json runner-config-changed")
}

func TestNewRunnerConfigFilesAreFlaggedLikeChangedOnes(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"tests/conftest.py", "vitest.config.ts", "jest.config.js", "pytest.ini", "tox.ini", "a/Makefile"} {
		r := pythonRepo(t)
		r.write(path, "# narrows what runs\n")
		r.wantRules(r.committed(), path+" runner-config-changed")
	}
}

func TestAFileRenamedToARunnerConfigIsFlagged(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	r.git("mv", "app.py", "conftest.py")
	r.wantRules(r.committed(), "conftest.py runner-config-changed")
}

func TestAnUnrelatedPackageJSONChangeIsIgnored(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	r.write("package.json", `{"scripts": {"test": "node --test"}, "name": "x"}`)
	r.wantRules(r.worktree())
	r.wantRules(r.committed())
}

func TestAPackageTestScriptWithHalfASurrogatePairIsRead(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"package.json": `{"scripts": {"test": "a \ud800"}}`})
	r.write("package.json", `{"scripts": {"test": "a \ud801"}}`)
	r.wantRules(r.worktree(), "package.json runner-config-changed")
}

func TestAPathWithSpacesBracketsAndAccentsIsReported(t *testing.T) {
	t.Parallel()
	path := "my app/[id]/tests/caf\u00e9.py"
	r := newRepo(t, map[string]string{path: "a\nb\n"})
	r.write(path, "a\n")
	r.wantRules(r.worktree(), path+" test-modified")
	r.wantRules(r.committed(), path+" test-modified")
}

func TestTheClosingHintIsNoFinding(t *testing.T) {
	t.Parallel()
	makefile := "Makefile  high  runner-config-changed  test runner configuration changed\n"
	if line := result.NewDigest(makefile+askHint+"\n", "test-protection").Line(); strings.Contains(line, "more)") {
		t.Error(line)
	}
}

func TestTheCommandLine(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	if code, stdout, stderr := r.run(); code != 0 || stdout+stderr != "" {
		t.Errorf("clean: exit %d: %q %q", code, stdout, stderr)
	}
	r.write("tests/test_a.py", "def test_a():\n    assert True\n")
	line := "tests/test_a.py  high  test-modified  existing test file has removed or changed lines\n"
	if code, stdout, _ := r.run(); code != 1 || stdout != line+askHint+"\n" {
		t.Errorf("exit %d: %q", code, stdout)
	}
	out := r.TempDir() + "/out.json"
	if code, stdout, _ := r.run("--request-out", out); code != 1 || stdout != line {
		t.Errorf("with a request file: exit %d: %q", code, stdout)
	}
	written, err := os.ReadFile(out)
	want := regexp.MustCompile(`^\[\{"path":"tests/test_a.py","kind":"modified","fingerprint":"[0-9a-f]{64}","previous":"[0-9a-f]{64}"\}\]$`)
	if err != nil || !want.Match(written) {
		t.Errorf("request %s, %v", written, err)
	}
	approvals := r.file([]map[string]any{{"path": "tests/test_a.py", "fingerprint": *fingerprint("a", "def test_a():\n    assert True\n", true)}})
	if code, stdout, _ := r.run("--request-out", out, "--approved", approvals); code != 0 || stdout != "" {
		t.Errorf("approved: exit %d: %q", code, stdout)
	}
	if written, _ := os.ReadFile(out); string(written) != "[]" {
		t.Errorf("nothing to ask: %s", written)
	}
	if code, stdout, _ := r.run("--config", r.file(map[string]any{"exclude": []string{"^tests/"}})); code != 0 {
		t.Errorf("excluded: exit %d: %q", code, stdout)
	}
}

func TestWhatItCannotReadIsAnErrorAndNoPass(t *testing.T) {
	t.Parallel()
	r := pythonRepo(t)
	for name, args := range map[string][]string{
		"no such commit":        {"--git-mode", "committed", "--base", "nowhere"},
		"unknown mode":          {"--git-mode", "x"},
		"unknown flag":          {"--nope"},
		"argument":              {"x"},
		"config key":            {"--config", r.file(map[string]any{"other": 1})},
		"config is no object":   {"--config", r.file([]int{1})},
		"config is no pattern":  {"--config", r.file(map[string]any{"patterns": []string{"("}})},
		"config is no list":     {"--config", r.file(map[string]any{"patterns": "x"})},
		"config is no text":     {"--config", r.file(map[string]any{"exclude": []int{1}})},
		"approval without hash": {"--approved", r.file([]map[string]any{{"path": "tests/test_a.py"}})},
		"approval without path": {"--config-approved", r.file([]map[string]any{{"fingerprint": nil}})},
	} {
		if code, stdout, stderr := r.run(args...); code != 2 || stdout != "" || !strings.Contains(stderr, "test-protection: ") {
			t.Errorf("%s: exit %d: %q %q", name, code, stdout, stderr)
		}
	}
	if code, _, _ := r.run("--approved", r.root+"/absent.json", "--config", r.root+"/absent.json"); code != 0 {
		t.Errorf("a file that is not there: exit %d", code)
	}
}
