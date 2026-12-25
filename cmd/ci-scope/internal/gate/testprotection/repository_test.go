// Where the files are read from: commits, the index, a sparse checkout, a folder of the project.
package testprotection

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

func TestAFolderOfTheProjectAsRootGivesTheSameFindings(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"sub/Cargo.toml": "a = 1\n", "sub/tests/a.py": "a\n", "sub/tests/longer.py": "a\n"})
	r.write("sub/Cargo.toml", "autotests = false\n")
	r.write("sub/tests/a.py", "b\n")
	r.write("sub/tests/longer.py", "a\nb\n")           // no finding
	r.write("tests/new.test.js", "it.skip('a', f);\n") // allow-skip: rule fixture
	_, whole, _ := r.run()
	r.root = filepath.Join(r.root, "sub")
	if code, stdout, stderr := r.run(); code != 1 || stdout != whole || strings.Count(stdout, "  high  ") != 2 || !strings.Contains(stdout, "tests/new.test.js:1") {
		t.Errorf("exit %d: %q %q", code, stdout, stderr)
	}
}

func TestAChangedFileOutsideASparseCheckoutIsRead(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"a/Cargo.toml": "a = 1\n", "b/x": ""})
	r.write("a/Cargo.toml", "autotests = false\n")
	r.git("add", "-A")
	r.git("update-index", "--skip-worktree", "a/Cargo.toml")
	r.remove("a/Cargo.toml")
	r.wantRules(r.worktree(), "a/Cargo.toml test-build-config-changed")
}

func TestAnEditedFileOutsideASparseCheckoutIsRead(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"a/Cargo.toml": "a = 1\n", "a/tests/t.js": "a\nb\n", "b/x": ""})
	r.git("sparse-checkout", "set", "--cone", "b")
	r.write("a/Cargo.toml", "autotests = false\n")
	r.write("a/tests/t.js", "a\n")
	items := r.wantRules(r.worktree(), "a/Cargo.toml test-build-config-changed", "a/tests/t.js test-modified")
	if len(items) != 1 || *items[0].Fingerprint != *fingerprint("t.js", "a\n", true) {
		t.Errorf("%+v", items)
	}
}

func TestAnApprovedMoveOfAnIgnoredSubmoduleApprovesNoOther(t *testing.T) {
	t.Parallel()
	inner := newRepo(t, map[string]string{"a": "1"})
	r := newRepo(t, map[string]string{"a": ""})
	r.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", inner.root, "tests/sub")
	r.git("config", "-f", ".gitmodules", "submodule.tests/sub.ignore", "all")
	r.rebase()
	sub := repo{t, filepath.Join(r.root, "tests/sub")}
	sub.git("commit", "-q", "--allow-empty", "-m", "2")
	scan := r.worktree()
	scan.Approved = approve(r.wantRules(scan, "tests/sub test-modified")...)
	r.wantRules(scan)
	sub.git("commit", "-q", "--allow-empty", "-m", "3")
	r.wantRules(scan, "tests/sub test-modified")
}

func TestAProjectFolderWithOddCharactersIsRead(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"nb\u00a0sp", `q"uo\te`, "co:lon", "caf\u00e9"} {
		r := newRepo(t, map[string]string{"tests/a.png": oldImage, "lib/a": "a", "lib/b": "b"})
		folder := filepath.Join(filepath.Dir(r.root), name)
		if err := os.Rename(r.root, folder); err != nil {
			t.Fatal(err)
		}
		r.root = folder
		old := time.Now().Add(-time.Hour) // git does not read an old file again, so it needs the project's object of it
		if err := os.Chtimes(filepath.Join(folder, "lib/b"), old, old); err != nil {
			t.Fatal(err)
		}
		r.git("update-index", "--refresh")
		r.git("rm", "-q", "lib/a") // now git makes the tree of lib anew
		r.write("tests/a.png", newImage)
		r.wantRules(r.worktree(), "tests/a.png test-modified")
	}
}

func TestASubmoduleThatIsNotCheckedOutHasTheCommitOfTheIndex(t *testing.T) {
	t.Parallel()
	inner := newRepo(t, map[string]string{"a": "1"})
	r := newRepo(t, map[string]string{"a": ""})
	r.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", inner.root, "tests/sub")
	r.rebase()
	r.git("submodule", "--quiet", "deinit", "-f", "tests/sub")
	r.git("update-index", "--cacheinfo", "160000,1111111111111111111111111111111111111111,tests/sub")
	_, inHook := r.scan(r.worktree())
	r.git("commit", "-qm", "bump")
	_, inCI := r.scan(Scan{Root: r.root, Changes: gitfiles.Changes{Committed: true, Base: "base", Head: "HEAD"}})
	if len(inHook) != 1 || !reflect.DeepEqual(inHook, inCI) {
		t.Errorf("hook %+v, CI %+v", inHook, inCI)
	}
}

func TestTheWorkingTreeIsReadWithoutWritingToTheProject(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/a.png": oldImage, "Makefile": "test:\n"})
	r.write("tests/a.png", newImage)
	r.write("Makefile", "test: a\n")
	state := func() string {
		var state strings.Builder
		for _, args := range [][]string{{"count-objects", "-v"}, {"ls-files", "-s"}} {
			output, err := gitfiles.Git(t.Context(), r.root, args...)
			if err != nil {
				t.Fatal(err)
			}
			state.WriteString(output)
		}
		return state.String()
	}
	before := state()
	objects := filepath.Join(r.root, ".git/objects")
	if err := os.Chmod(objects, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(objects, 0o700) }()
	r.wantRules(r.worktree(), "tests/a.png test-modified", "Makefile runner-config-changed")
	if after := state(); after != before {
		t.Errorf("before %s\nafter %s", before, after)
	}
}

func TestACommitIsReadAndNotTheFilesOnDisk(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/a.rs": firstTest, "tests/b.rs": secondTest, "a": ""})
	r.remove("tests/a.rs")
	r.write("tests/new.test.js", "it.skip('a', f);\n") // allow-skip: rule fixture
	scan := r.committed()
	r.remove("tests/new.test.js")
	r.write("target/a.rs", firstTest)
	r.wantRules(scan, "tests/a.rs test-deleted", "tests/new.test.js:1 test-skip-added")
}

func TestATestTakenOutOfGitButLeftOnDiskIsNoMove(t *testing.T) {
	t.Parallel()
	r := rustRepo(t)
	r.git("rm", "-q", "--cached", "tests/big.rs")
	r.wantRules(r.worktree(), "tests/big.rs test-deleted")
}

func TestAFileNamedWithDecomposedLettersIsRead(t *testing.T) {
	t.Parallel()
	const name, folder = "tests/e\u0301.test.js", "e\u0301/Makefile"
	r := newRepo(t, map[string]string{"a": ""})
	r.git("config", "core.precomposeunicode", "false") // as a Linux machine commits them
	r.write(name, "a\n")
	r.write(folder, "a:\n")
	r.rebase()
	r.write(name, "b\n")
	r.write(folder, "b:\n")
	r.write("tests/e\u0301new.test.js", "it.skip('a', f);\n") // allow-skip: rule fixture
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "c")
	r.git("config", "core.precomposeunicode", "true")
	scan := Scan{Root: r.root, Changes: gitfiles.Changes{Committed: true, Base: "base", Head: "HEAD"}}
	r.wantRules(scan, name+" test-modified", folder+" runner-config-changed", "tests/e\u0301new.test.js:1 test-skip-added")
}
