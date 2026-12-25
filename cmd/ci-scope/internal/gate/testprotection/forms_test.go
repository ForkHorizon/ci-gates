// Changes git shows in another form: links, submodules, filters, attributes and paths that look like patterns.
package testprotection

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/protectedfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

func (r repo) link(target, path string) {
	r.Helper()
	fresh := filepath.Join(r.root, path+".new")
	if err := os.Symlink(target, fresh); err != nil {
		r.Fatal(err)
	}
	if err := os.Rename(fresh, filepath.Join(r.root, path)); err != nil {
		r.Fatal(err)
	}
}

// wantSameItems checks the findings of the hook and of CI, and that both ask the owner about the same content.
func (r repo) wantSameItems(want string) []Item {
	r.Helper()
	inHook := r.wantRules(r.worktree(), want)
	inCI := r.wantRules(r.committed(), want)
	if len(inHook) == 0 || inHook[0].Fingerprint == nil || !reflect.DeepEqual(inHook, inCI) {
		r.Errorf("hook %+v, CI %+v", inHook, inCI)
	}
	return inCI
}

func (r repo) rebase() { r.commit(); r.git("branch", "-f", "base") }

func TestAChangedLinkIsATestEdit(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/a.rs": oldDaemon, "tests/b.rs": newDaemon})
	r.link("a.rs", "tests/link.rs")
	r.rebase()
	r.link("b.rs", "tests/link.rs")
	r.wantSameItems("tests/link.rs test-modified")
}

func TestATestReplacedByALinkIsATestEdit(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/a.rs": oldDaemon, "other.rs": ""})
	r.link("../other.rs", "tests/a.rs")
	r.wantSameItems("tests/a.rs test-modified")
}

func TestARunnerConfigThatIsALinkCountsWithAnyChange(t *testing.T) {
	t.Parallel()
	for path, rule := range map[string]string{"c/Cargo.toml": "test-build-config-changed", "c/package.json": "runner-config-changed", "c/Makefile": "runner-config-changed"} {
		r := newRepo(t, map[string]string{"a": "", "b": "[[test]]\n", "c/x": ""})
		r.link("../a", path)
		r.rebase()
		r.link("../b", path)
		r.wantRules(r.worktree(), path+" "+rule)
		r.wantRules(r.committed(), path+" "+rule)
	}
}

func TestARunnerConfigThatBecomesALinkIsReported(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"c/Cargo.toml": "a = 1\n", "b": "[[test]]\n"})
	r.link("../b", "c/Cargo.toml")
	r.wantRules(r.worktree(), "c/Cargo.toml test-build-config-changed")
	r.wantRules(r.committed(), "c/Cargo.toml test-build-config-changed")
}

func TestAnApprovedSubmoduleCommitApprovesNoOther(t *testing.T) {
	t.Parallel()
	inner := newRepo(t, map[string]string{"a": "1"})
	r := newRepo(t, map[string]string{"a": ""})
	r.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", inner.root, "tests/sub")
	r.rebase()
	sub := repo{t, filepath.Join(r.root, "tests/sub")}
	sub.git("commit", "-q", "--allow-empty", "-m", "2")
	approved := approve(r.wantSameItems("tests/sub test-modified")...)
	sub.git("commit", "-q", "--allow-empty", "-m", "3")
	scan := r.committed()
	scan.Approved = approved
	r.wantRules(scan, "tests/sub test-modified")
}

func TestAFileGitConvertsHasOneFingerprintInTheHookAndInCI(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{".gitattributes": "*.png filter=short\n*.txt text\n", "tests/a.png": oldImage, "tests/a.txt": "\xe9\n"})
	r.git("config", "filter.short.clean", "shasum")
	r.rebase()
	r.write("tests/a.png", newImage)
	r.wantSameItems("tests/a.png test-modified")
	r.rebase()
	r.write("tests/a.txt", "\xe8\r\n")
	r.wantSameItems("tests/a.txt test-modified")
}

func TestAPathThatLooksLikeAPatternIsThatFileOnly(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/[ID].test.ts": "a\nb\n", "tests/I.test.ts": "a\n"})
	r.write("tests/[ID].test.ts", "a\n")
	r.write("tests/I.test.ts", "a\nb\n")
	r.wantSameItems("tests/[ID].test.ts test-modified")
}

func TestGitSettingsOfTheProjectHideNothing(t *testing.T) {
	t.Parallel()
	const old = "it('a', f);\nit.skip('old', f);\nit('b', f);\n" // allow-skip: rule fixture
	r := newRepo(t, map[string]string{"tests/a.test.js": old, ".gitattributes": "tests/nodiff.* -diff\ntests/conv.* diff=conv\n"})
	r.git("config", "diff.interHunkContext", "9")
	r.git("config", "diff.conv.textconv", "true")
	r.git("config", "diff.external", "true")
	r.write("tests/a.test.js", "it('0', f);\n"+old+"it('c', f);\n")
	skip := "it.skip('new', f);\n" // allow-skip: rule fixture
	r.write("tests/nodiff.test.js", skip)
	r.write("tests/conv.test.js", skip)
	r.write("tests/nul.test.js", "// \x00\n"+skip)
	r.wantRules(r.committed(), "tests/nodiff.test.js:1 test-skip-added", "tests/conv.test.js:1 test-skip-added", "tests/nul.test.js:2 test-skip-added")
}

func TestAPackageJSONNobodyCanReadCountsWithAnyChange(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"package.json": `{"x": NaN, "scripts": {"test": "jest"}}`})
	r.write("package.json", `{"x": NaN, "scripts": {"test": "true"}}`)
	r.wantRules(r.committed(), "package.json runner-config-changed")
}

func TestPatternsWrittenForPythonKeepTheirMeaning(t *testing.T) {
	t.Parallel()
	for pattern, matches := range map[string]string{`^sp[a-z]{,9}/`: "specs/a.x", `^\w+/a\.x$`: "перевірки/a.x", `^[\w-]+/a`: "пере-вірки/a.x", `^a\{,2\}$`: "a{,2}", `^[{,]w$`: "{w", `^\d\s\w[\d]$`: "٣\u00a0я٣", `^[]\w]+-[^]\d]$`: "é]-é", `^\W\D\S$`: "-éé", `^[[\w]$`: "[", `^[[]$`: "[", `^\\w$`: `\w`} {
		compiled, err := compilePython(pattern)
		if err != nil || !compiled.MatchString(matches) {
			t.Errorf("%s does not match %s: %v", pattern, matches, err)
		}
	}
	if compiled, err := compilePython(`^[{,]w$`); err != nil || compiled.MatchString("0w") {
		t.Errorf("a class got a new character: %v", err)
	}
	for _, pattern := range []string{`^specs/(?!gen)`, `^[^\W\d]$`} {
		if _, err := compilePython(pattern); err == nil {
			t.Errorf("%s is read as something else", pattern)
		}
	}
}

func TestTheWholeContentOfAFileThatIsNotUTF8Counts(t *testing.T) {
	t.Parallel()
	if protectedfiles.ContentFingerprint("a\xff\n") == protectedfiles.ContentFingerprint("a\xff\r\n") {
		t.Error("two contents, one fingerprint")
	}
}

func TestTheGuardProtectsAPathThatLooksLikeAPattern(t *testing.T) {
	r := newRepo(t, map[string]string{"tests/I.test.ts": "a\n"})
	t.Setenv(guardOverride, "")
	if r.guard("tests/[ID].test.ts") != 0 {
		t.Error("a new file is refused because another one matches its name")
	}
}

func TestAnObjectGitCannotReadIsAnErrorAndNoPass(t *testing.T) {
	t.Parallel()
	for path, content := range map[string]string{"Cargo.toml": "autotests = false\n", "package.json": `{"scripts": {"test": "true"}}`, "tests/a.png": newImage} {
		for _, lost := range []string{"HEAD", "base"} {
			r := newRepo(t, map[string]string{path: "{}"})
			r.write(path, content)
			r.commit()
			id, err := gitfiles.Git(t.Context(), r.root, "rev-parse", lost+":"+path)
			if err != nil {
				t.Fatal(err)
			}
			id = strings.TrimSpace(id)
			r.remove(filepath.Join(".git/objects", id[:2], id[2:]))
			if code, stdout, stderr := r.run("--git-mode", "committed", "--base", "base"); code != 2 || stderr == "" {
				t.Errorf("%s without its %s: exit %d: %q %q", path, lost, code, stdout, stderr)
			}
		}
	}
}

func TestTheIndexDecidesWhatACommitKeeps(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/crlf.txt": "\xe9\r\nb\r\n", "tests/a.txt": "\xe9\n"})
	r.git("config", "core.autocrlf", "true")
	r.git("config", "core.safecrlf", "true")
	r.write("tests/crlf.txt", "\xe8\r\nb\r\n") // stored with CRLF, so it stays so
	r.wantRules(r.worktree(), "tests/crlf.txt test-modified")
	_, inHook := r.scan(r.worktree())
	r.git("config", "core.safecrlf", "false")
	if _, inCI := r.scan(r.committed()); !reflect.DeepEqual(inHook, inCI) {
		t.Errorf("hook %+v, CI %+v", inHook, inCI)
	}
}

func TestASubmoduleTheProjectTellsGitToIgnoreIsATestEdit(t *testing.T) {
	t.Parallel()
	inner := newRepo(t, map[string]string{"a": "1"})
	r := newRepo(t, map[string]string{"a": ""})
	r.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", inner.root, "tests/sub")
	r.git("config", "-f", ".gitmodules", "submodule.tests/sub.ignore", "all")
	r.rebase()
	r.git("update-index", "--cacheinfo", "160000,1111111111111111111111111111111111111111,tests/sub")
	r.git("commit", "-qm", "bump")
	r.wantRules(Scan{Root: r.root, Changes: gitfiles.Changes{Committed: true, Base: "base", Head: "HEAD"}}, "tests/sub test-modified")
}

func TestASkipInAFileOfAnotherEncodingOnDiskIsFound(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/FooTests.cs": "[Test]\n", "a": ""})
	r.write(".gitattributes", "*.cs working-tree-encoding=UTF-16LE-BOM\n")
	wide := "\xff\xfe"
	for _, letter := range "[Test]\n[Ignore(\"x\")]\n" { // allow-skip: rule fixture
		wide += string(letter) + "\x00"
	}
	r.write("tests/FooTests.cs", wide)
	r.wantRules(r.worktree(), "tests/FooTests.cs:2 test-skip-added")
	r.wantRules(r.committed(), "tests/FooTests.cs:2 test-skip-added")
}

func TestGitOptionsInTheEnvironmentChangeNothing(t *testing.T) {
	r := newRepo(t, map[string]string{"tests/a.test.js": "it('a', f);\nit.skip('old', f);\n"}) // allow-skip: rule fixture
	r.write("tests/a.test.js", "it('0', f);\nit('a', f);\nit.skip('old', f);\n")               // allow-skip: rule fixture
	t.Setenv("GIT_DIFF_OPTS", "-u3")
	r.wantRules(r.worktree())
}
