// Edits to existing tests pass only with the owner's approval of exactly that content.
package testprotection

import (
	"reflect"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/protectedfiles"
)

const (
	daemon    = "crates/x/tests/daemon.rs"
	oldDaemon = "fn old() {}\nfn keep() {}\n"
	newDaemon = "fn new_behavior() {}\nfn keep() {}\n"
)

func editedRepo(t *testing.T, more map[string]string) repo {
	files := map[string]string{daemon: oldDaemon}
	for path, content := range more {
		files[path] = content
	}
	r := newRepo(t, files)
	r.write(daemon, newDaemon)
	return r
}

func approval(path, content string) gate.File {
	return gate.File{Path: path, Fingerprint: text(protectedfiles.Fingerprint(path, content))}
}

func TestAnEditWithoutApprovalIsListedForTheOwner(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, nil)
	want := []Item{{daemon, "modified", text(protectedfiles.Fingerprint(daemon, newDaemon)), text(protectedfiles.Fingerprint(daemon, oldDaemon))}}
	if items := r.wantRules(r.worktree(), daemon+" test-modified"); !reflect.DeepEqual(items, want) {
		t.Errorf("worktree: %+v", items)
	}
	if items := r.wantRules(r.committed(), daemon+" test-modified"); !reflect.DeepEqual(items, want) {
		t.Errorf("committed: %+v", items)
	}
}

func TestOnlyTheApprovedContentPasses(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, nil)
	scan := r.worktree()
	scan.Approved = []gate.File{{Path: daemon}, approval("other.rs", newDaemon), approval(daemon, newDaemon)}
	scan.Approved = scan.Approved[:2] // a deletion, and this content at another path
	r.wantRules(scan, daemon+" test-modified")
	scan.Approved = []gate.File{approval(daemon, newDaemon)}
	if items := r.wantRules(scan); items != nil {
		t.Errorf("asks for %+v", items)
	}
	r.write(daemon, newDaemon+"// more\n")
	r.wantRules(scan, daemon+" test-modified")
}

func TestLineEndingsDoNotChangeAFingerprint(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, nil)
	r.write(daemon, "fn new_behavior() {}\r\nfn keep() {}\r\n")
	scan := r.worktree()
	scan.Approved = []gate.File{approval(daemon, newDaemon)}
	r.wantRules(scan)
}

func TestAnApprovedDeletionPassesAndAMissingOneDoesNot(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, nil)
	r.remove(daemon)
	scan := r.worktree()
	scan.Approved = []gate.File{approval(daemon, oldDaemon)}
	r.wantRules(scan, daemon+" test-deleted")
	scan.Approved = []gate.File{{Path: daemon}}
	r.wantRules(scan)
}

func TestARenameNeedsBothApprovals(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{daemon: oldDaemon, "tests/a.rs": ""})
	r.git("mv", daemon, "tests/moved.rs")
	scan := r.committed()
	for _, half := range [][]gate.File{{{Path: daemon}}, {approval("tests/moved.rs", oldDaemon)}} {
		scan.Approved = half
		r.wantRules(scan, daemon+" test-renamed")
	}
	scan.Approved = []gate.File{{Path: daemon}, approval("tests/moved.rs", oldDaemon)}
	r.wantRules(scan)
}

func TestRunnerConfigIsClearedOnlyByTheProtectedFileApprovalOfThatContent(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, map[string]string{"conftest.py": "x = 1\n"})
	r.write("conftest.py", "x = 2\n")
	scan := r.worktree()
	scan.Approved = []gate.File{approval("conftest.py", "x = 2\n"), approval(daemon, newDaemon)}
	r.wantRules(scan, "conftest.py runner-config-changed") // it is no test edit
	scan.ConfigApproved = []gate.File{approval("conftest.py", "x = 3\n"), {Path: "conftest.py"}}
	r.wantRules(scan, "conftest.py runner-config-changed")
	scan.ConfigApproved = []gate.File{approval("conftest.py", "x = 2\n")}
	r.wantRules(scan)
}

func TestACargoTestTargetIsClearedOnlyByItsWholeContent(t *testing.T) {
	t.Parallel()
	cargo := "[package]\nname = \"x\"\nautotests = false\n"
	hub := cargo + "\n[[test]]\nname = \"hub\"\npath = \"tests/hub.rs\"\n"
	r := newRepo(t, map[string]string{"Cargo.toml": cargo})
	r.write("Cargo.toml", hub)
	scan := r.worktree()
	if protectedfiles.Fingerprint("Cargo.toml", hub) != protectedfiles.Fingerprint("Cargo.toml", cargo) {
		t.Error("a protected fingerprint covers [[test]]")
	}
	scan.ConfigApproved = []gate.File{approval("Cargo.toml", hub)}
	r.wantRules(scan, "Cargo.toml test-build-config-changed")
	scan.ConfigApproved = []gate.File{{Path: "Cargo.toml", Fingerprint: text(protectedfiles.ContentFingerprint(hub))}}
	r.wantRules(scan)
	r.write("Cargo.toml", cargo+"\n[[test]]\nname = \"other\"\n")
	r.wantRules(scan, "Cargo.toml test-build-config-changed")
}
