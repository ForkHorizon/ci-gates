// Rust scenarios: moved, disabled and ignored tests.
package testprotection

import (
	"maps"
	"strings"
	"testing"
)

const (
	firstTest  = "#[test]\nfn one() {\n    assert_eq!(1, 1);\n}\n\n"
	secondTest = "#[tokio::test(flavor = \"multi_thread\")]\nasync fn two() {\n    assert!(true);\n    assert!(2 > 1);\n}\n"
	cargoFile  = "[package]\nname = \"x\"\n"
)

func rustRepo(t *testing.T) repo {
	return newRepo(t, map[string]string{"tests/big.rs": firstTest + secondTest, "Cargo.toml": cargoFile})
}

func TestADeletedRustFileIsAMoveOnlyWithAllItsTestsAndAssertions(t *testing.T) {
	t.Parallel()
	r := rustRepo(t)
	r.remove("tests/big.rs")
	r.wantRules(r.worktree(), "tests/big.rs test-deleted")
	r.write("tests/big/a.rs", firstTest)
	r.wantRules(r.worktree(), "tests/big.rs test-deleted")
	r.write("tests/big/b.rs", strings.Replace(secondTest, "assert!(2 > 1);", "", 1))
	r.wantRules(r.worktree(), "tests/big.rs test-deleted")
	r.write("tests/big/b.rs", secondTest)
	r.wantRules(r.worktree())
}

func TestALeftoverOfADeletedRustFileIsNoMove(t *testing.T) {
	t.Parallel()
	r := rustRepo(t)
	r.remove("tests/big.rs")
	scan := r.committed()
	r.write("tests/big.rs", firstTest+secondTest) // on disk, but not in the commit
	r.wantRules(scan, "tests/big.rs test-deleted")
}

func TestADeletedFileOfAnotherLanguageOrWithoutTestsIsNoMove(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/a.rs": "fn helper() {}\n", "tests/a.py": firstTest, "src/a.rs": firstTest})
	r.remove("tests/a.rs")
	r.remove("tests/a.py")
	r.wantRules(r.worktree(), "tests/a.rs test-deleted", "tests/a.py test-deleted")
}

func TestTurningOffTestDiscoveryInCargoTomlIsFlagged(t *testing.T) {
	t.Parallel()
	r := rustRepo(t)
	for _, more := range []string{"autotests = false\n", "\n[[test]]\nname = \"big\"\npath = \"tests/other.rs\"\n", "[lib]\ntest = false\n", "harness=false"} {
		r.write("Cargo.toml", cargoFile+more)
		r.wantRules(r.worktree(), "Cargo.toml test-build-config-changed")
	}
	r.wantRules(r.committed(), "Cargo.toml test-build-config-changed")
}

func TestUnrelatedCargoTomlEditsPass(t *testing.T) {
	t.Parallel()
	r := rustRepo(t)
	r.write("Cargo.toml", cargoFile+"version = \"2\" # autotests = false\n[dependencies]\nfoo = \"1\"\ntest = \"1\"\n")
	r.wantRules(r.worktree())
}

func TestNewIgnoreAndEmptyCfgMarkersAreFlagged(t *testing.T) {
	t.Parallel()
	r := rustRepo(t)
	r.write("tests/new.rs", "#[test]\n#[ignore]\nfn a() {}\n\n#[cfg(any())]\n#[test]\nfn b() {}\n") // allow-skip: rule fixture
	r.git("add", "-N", "tests/new.rs")
	r.wantRules(r.worktree(), "tests/new.rs:2 test-skip-added", "tests/new.rs:5 test-skip-added")
}

func TestRustTestsCountsTheAssertionsOfEachTest(t *testing.T) {
	t.Parallel()
	source := "}\n#[test]\npub(crate) fn a() { if x { assert!(1); } assert_eq!(1, 1);assert!(2) }\n assert!(3);\n" +
		"#[rstest::test]\n#[case(1)]\nasync fn \u00e9t\u00e9() { my_assert!(1); debug_assert!(2); }\n" +
		"#[test_case]\nfn no() {}\n#[test\u00e9]\nfn neither() {}\n#[test]\nfn a() { assert!(1) }\n#[test]\nfn open() { assert!(1)\n"
	want := map[string]int{"a": 3, "\u00e9t\u00e9": 0, "open": 1}
	if got := rustTests(source); !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}
