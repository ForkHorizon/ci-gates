// Copies between files, and files that git and the disk spell differently.
package gate_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestACopyOfAnIgnoredFileIsNotReported(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("ignored/original.py", other)
	r.write("fresh.py", other)
	r.passes(copies.gate, worktree)
	r.git("add", "-f", "ignored/original.py")
	r.reports(copies.gate, worktree, "fresh.py:1 duplicates: ignored/original.py:1-12", "ignored/original.py:1 duplicates: fresh.py:1-12")
}

func TestShortAndOldCopiesAreNotReported(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("old.py", block)
	r.commit()
	lines := strings.SplitAfter(block, "\n")
	r.write("nine.py", strings.Join(lines[:9], ""))
	r.passes(copies.gate, worktree)
	r.write("ten.py", strings.Join(lines[:10], ""))
	r.reports(copies.gate, worktree, "ten.py:1 duplicates: old.py:1-10")
}

func TestGeneratedNamesAreSkippedAndLettersOfAnEndingDoNotMatter(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("copy.generated.py", block)
	r.write("copy.compiled.py", block)
	r.passes(copies.gate, worktree)
	r.write("COPY.PY", block)
	r.write("X.TS", forbidden.text)
	r.reports(copies.gate, worktree, "COPY.PY:1 duplicates: source.py:2-13")
	r.reports(forbidden.gate, worktree, "X.TS:2 no-empty-catch")
}

func TestIgnoredPathsOfTheOwner(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("internal/core/dbq/sub/more.go", block)
	r.write("web/src/api/generated.ts", block)
	r.ignore = []string{"internal/core/dbq/**", "web/src/api/generated.ts"}
	r.passes(copies.gate, worktree)
	r.write("internal/core/jobs.go", block)
	r.reports(copies.gate, worktree, "internal/core/jobs.go:1 duplicates: source.py:2-13")
	r.ignore = append(r.ignore, "source.py") // no copy may be compared with an ignored file either
	r.passes(copies.gate, worktree)
}

func TestOneFileUnderTwoSpellingsIsNotItsOwnCopy(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("Fresh.py", other)
	if !r.has("fresh.py") {
		t.Skip("this disk tells upper and lower case apart") // allow-skip: needs a disk that ignores case, as on a Mac
	}
	r.listed = []string{"Fresh.py", "fresh.py", "source.py"}
	r.passes(copies.gate, worktree)
	if err := os.Link(filepath.Join(r.root, "Fresh.py"), filepath.Join(filepath.Dir(r.root), "elsewhere.py")); err != nil {
		t.Fatal(err)
	}
	r.passes(copies.gate, worktree)
	r.write("second.py", other) // a real copy is still found, whichever spelling git reported as added
	r.listed = []string{"FRESH.py", "Fresh.py", "second.py"}
	r.reports(copies.gate, worktree, "Fresh.py:1 duplicates: second.py:1-12", "second.py:1 duplicates: Fresh.py:1-12")
}

func TestTwoHardLinksAreCopies(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("one.py", other)
	if err := os.Link(filepath.Join(r.root, "one.py"), filepath.Join(r.root, "two.py")); err != nil {
		t.Fatal(err)
	}
	r.reports(copies.gate, worktree, "one.py:1 duplicates: two.py:1-12", "two.py:1 duplicates: one.py:1-12")
}

func TestASmallFileInOtherLettersDoesNotHideACopy(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("original.py", other)
	r.commit()
	r.index("Foo.py", "x = 1\n")
	r.index("foo.py", other)
	r.checkout()
	r.write("foo.py", other) // on a disk that ignores case only one of the two is left
	name := "foo.py"
	if r.has("FOO.PY") {
		name = "Foo.py"
	}
	got := r.run(copies.gate, committed)
	if !strings.Contains(strings.ToLower(got.Detail), strings.ToLower(name)+":1 duplicates: original.py:1-12") {
		t.Errorf("%+v", got)
	}
}

func TestAFolderThatIsSkippedOnlyInGitsSpellingIsChecked(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.index("Build/keep.txt", "keep\n")
	for _, each := range ported {
		r.index("build/"+each.name, each.text)
	}
	r.checkout()
	if !r.has("Build/x.ts") {
		t.Skip("this disk tells upper and lower case apart") // allow-skip: needs a disk that ignores case, as on a Mac
	}
	r.ignore = []string{"build/*", "build"}
	for at, each := range ported {
		r.reports(each.gate, committed, inFolder("build", at))
	}
}

func TestAnUnchangedFileWithADecomposedNameIsNotNew(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.git("config", "core.precomposeunicode", "true") // the default of git init on a Mac
	for _, each := range ported {
		folder := "cafe\u0301/cafe\u0301-"
		if each.name == docs.name {
			folder = "cafe\u0301/"
		}
		r.index(folder+each.name, each.text)
	}
	r.checkout()
	for _, each := range ported {
		r.passes(each.gate, worktree)
	}
}
