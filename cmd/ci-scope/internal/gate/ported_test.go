// What the four gates look at, open and report. Each test is named after what tests/progress/test_*_git_list.py checks.
package gate_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// inFolder is the finding of the gate's file in this folder.
func inFolder(folder string, at int) string {
	return folder + "/" + ported[at].name + ported[at].says
}

func TestAnIgnoredFileIsNeitherOpenedNorReportedUntilItIsTracked(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.bad("ignored")
	r.closed("ignored/x.ts", "ignored/copy.py", "ignored/plain.py", "ignored/AGENTS.md")
	for _, each := range ported {
		r.passes(each.gate, worktree)
	}
	for _, each := range ported {
		if err := os.Chmod(filepath.Join(r.root, "ignored", each.name), 0o600); err != nil {
			t.Fatal(err)
		}
		r.git("add", "-f", "ignored/"+each.name)
	}
	for at, each := range ported {
		r.reports(each.gate, worktree, inFolder("ignored", at))
	}
	r.git("commit", "-qm", "tracked")
	for at, each := range ported {
		r.reports(each.gate, committed, inFolder("ignored", at))
		r.passes(each.gate, worktree)
	}
}

func TestAnUntrackedFileIsReportedInTheWorkingTreeOnly(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.commit() // HEAD~1...HEAD is empty
	r.bad("new")
	for at, each := range ported {
		r.reports(each.gate, worktree, inFolder("new", at))
		r.passes(each.gate, committed)
	}
}

func TestSkippedFolders(t *testing.T) {
	t.Parallel()
	for folder, reported := range map[string]string{ // the gates that look into the folder
		"node_modules": "docs", "deep/node_modules/a": "docs", "vendor": "docs", "Pods": "docs",
		"tests": "roles docs", "test": "roles docs", "deep/fixtures/a": "roles docs", ".build": "roles docs",
		"build": "forbidden copies docs", "dist": "forbidden copies docs", "bin": "forbidden copies docs",
		"kept/vendor.d": "forbidden copies roles docs", "kept/bin.d": "forbidden copies roles docs",
		"Tests": "forbidden copies roles docs",
	} {
		t.Run(strings.ReplaceAll(folder, "/", "_"), func(t *testing.T) {
			t.Parallel()
			r := newRepository(t)
			r.bad(folder)
			r.commit()
			for at, name := range []string{"forbidden", "copies", "roles", "docs"} {
				if strings.Contains(reported, name) {
					r.reports(ported[at].gate, committed, inFolder(folder, at))
				} else {
					r.passes(ported[at].gate, committed)
				}
			}
		})
	}
}

func TestDeletedLinkedAndMovedAwayFilesAreSkipped(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	for _, folder := range []string{"gone", "real", "swapped"} {
		r.bad(folder)
	}
	if err := os.Mkdir(filepath.Join(r.root, "links"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, each := range ported {
		if err := os.Symlink("../real/"+each.name, filepath.Join(r.root, "links", each.name)); err != nil {
			t.Fatal(err)
		}
	}
	r.commit()
	outside := filepath.Join(filepath.Dir(r.root), "outside")
	if err := os.Rename(filepath.Join(r.root, "swapped"), outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(r.root, "swapped")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(r.root, "gone")); err != nil {
		t.Fatal(err)
	}
	for at, each := range ported {
		r.reports(each.gate, committed, inFolder("real", at))
	}
}

func TestUnusualNames(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.bad("é ü/a b")
	const folder = "é%20ü/a%20b" // in a result a space of a path is written so
	for at, each := range ported {
		r.reports(each.gate, worktree, inFolder(folder, at))
	}
	r.commit()
	for at, each := range ported {
		r.reports(each.gate, committed, inFolder(folder, at))
	}
}

func TestFindingsAreInTheOrderOfThePaths(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	for _, folder := range []string{"b", "a/z", "a"} {
		r.bad(folder)
	}
	for at, each := range ported {
		if at == 1 {
			continue // the copies are each other's copies
		}
		r.reports(each.gate, worktree, inFolder("a", at), inFolder("a/z", at), inFolder("b", at))
	}
	mixed := newRepository(t)
	mixed.write("a/x.ts", "// Runs.\nrun()\n")
	mixed.write("c/x.ts", "// Runs.\nrun()\n")
	mixed.commit()
	for _, folder := range []string{"a", "b", "c"} { // git prints the untracked b/ first
		mixed.write(folder+"/x.ts", forbidden.text)
	}
	mixed.reports(forbidden.gate, worktree, inFolder("a", 0), inFolder("b", 0), inFolder("c", 0))
}

func TestGitThatFailsFailsTheGates(t *testing.T) {
	t.Parallel()
	plain := &repository{T: t, root: t.TempDir()}
	empty := &repository{T: t, root: t.TempDir()}
	empty.git("init", "-q")
	r := newRepository(t)
	for _, each := range ported {
		if got := plain.run(each.gate, worktree); got.Status != result.Failed || !got.Unstructured { // git prints its usage
			t.Errorf("%s without a repository: %+v", each.gate.ID(), got)
		}
		empty.fails(each.gate, worktree, "HEAD")
		r.fails(each.gate, gitfiles.Changes{Committed: true, Base: "gone", Head: "HEAD"}, "gone...HEAD")
		r.fails(each.gate, gitfiles.Changes{Committed: true, Head: "HEAD"}, "the commits to compare are not known")
	}
}

func TestAFileThatCannotBeReadFailsTheGate(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.bad("new")
	r.commit()
	r.closed("new/x.ts", "new/copy.py", "new/plain.py", "new/AGENTS.md")
	for _, each := range ported {
		r.fails(each.gate, committed, "permission denied")
	}
}

func TestTheGivenListWins(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.bad("kept")
	r.bad("dropped")
	r.listed = []string{"source.py", "kept/x.ts", "kept/copy.py", "kept/plain.py", "kept/AGENTS.md"}
	for at, each := range ported {
		r.reports(each.gate, worktree, inFolder("kept", at))
	}
}

func TestOnlyFilesWithNewLinesAreOpened(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.bad("old")
	r.commit()
	r.bad("new")
	r.commit()
	r.closed("source.py", "old/x.ts", "old/plain.py", "old/AGENTS.md")
	r.reports(forbidden.gate, committed, inFolder("new", 0))
	r.reports(roles.gate, committed, inFolder("new", 2))
	r.reports(docs.gate, committed, inFolder("new", 3))
}

func TestAChangedFileNeedsNoHeader(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("old.py", "x = 1\n")
	r.commit()
	r.write("old.py", "x = 2\n")
	r.passes(roles.gate, worktree)
	r.commit()
	r.closed("old.py")
	r.passes(roles.gate, committed)
}

func TestAFileThatOnlyLostLinesIsNotOpened(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("AGENTS.md", docs.text+"plain\n")
	r.write("x.ts", forbidden.text+"run()\n")
	r.commit()
	r.write("AGENTS.md", docs.text)
	r.write("x.ts", forbidden.text)
	r.commit()
	r.closed("AGENTS.md", "x.ts")
	r.passes(docs.gate, committed)
	r.passes(forbidden.gate, committed)
}

func TestAgentDocsByNameInAnyLetters(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("AGENTS.md", "Existing note from 2026-01-01.\n")
	r.write("README.md", "Dated 2026-01-01.\n")
	r.commit()
	r.passes(docs.gate, worktree)
	r.write("AGENTS.md", "Existing note from 2026-01-01.\nStatus as of today.\n")
	r.write("README.md", "Dated 2026-01-01.\nUpdated on Monday.\n")
	r.write("docs/AGENTS.MD", docs.text)
	r.write("sub/Claude.md", docs.text)
	r.reports(docs.gate, worktree, "AGENTS.md:2 no-updated-marker", "docs/AGENTS.MD:1 no-date", "sub/Claude.md:1 no-date")
}

func TestFilesThatNeedNoHeader(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	for name, text := range map[string]string{
		"__init__.py": "", "__main__.py": "x = 1\n", "gen.py": "# Generated by x.\ny = 1\n",
		"has.py": "\"\"\"Has one.\"\"\"\n", "notes.md": "# x\n", "x.rs": "fn x() {}\n",
	} {
		r.write(name, text)
	}
	r.passes(roles.gate, worktree)
	r.write("PLAIN.PY", "x = 1\n")
	r.write("bare.swift", "import SwiftUI\n")
	r.reports(roles.gate, worktree, "PLAIN.PY:1 missing-file-header", "bare.swift:1 missing-file-header")
}

func TestATooLargeFileIsReported(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("big.rs", "#[allow(a)]\n"+strings.Repeat("// x\n", 200_000))
	r.write("fits.rs", strings.Repeat("// x\n", 200_000))
	r.reports(forbidden.gate, worktree, "big.rs:1 file-too-large")
}

func TestBrokenCharactersDoNotStopAScan(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("blob.py", "\xdb\xff\x00 not utf-8\n")
	for _, each := range []gate.Gate{copies.gate, forbidden.gate, docs.gate} {
		r.passes(each, worktree)
	}
	r.write("x.ts", "// Runs.\n\xe2\x82 // allow-no-any: \xff\nlet a: any\n")
	r.passes(forbidden.gate, worktree)
	r.reports(roles.gate, worktree, "blob.py:1 missing-file-header")
}
