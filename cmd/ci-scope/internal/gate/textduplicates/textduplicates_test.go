// Which lines count for a copy, and which files the owner's patterns leave out.
package textduplicates

import (
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

func TestSignificantLines(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]bool{
		"import os": false, "# note": false, "  ": false, "value = 1": true, "}": false, "*args = values": true,
		"* a comment": false, "*": true, "/* c": false, "*/ c": false, "//c": false, "})]; ,": false, "import": true,
		"from a import b": false, "from a import": true, "from a": true, "importer = 1": true, "\u00a0\x1f": false,
		"import\u00a0os": false, "}\u3000)": false, "\u200b": true,
	} {
		if got := isSignificant(strings.FieldsFunc(line, result.IsSpace)); got != want {
			t.Errorf("%q: %v", line, got)
		}
	}
}

func TestLinesAreEqualWhateverTheirSpaces(t *testing.T) {
	t.Parallel()
	known := map[string]int{}
	one := significant("a.py", "import os\n\n  x  =\u00a01\n# c\ny = 2\u0085x = 1", known)
	two := significant("b.py", "y\x1f=\t2\ny = 3", known)
	if !slices.Equal(one.numbers, []int{3, 5, 6}) || one.values[0] != one.values[2] || one.values[0] == one.values[1] ||
		!slices.Equal(two.values, []int{one.values[1], 2}) {
		t.Errorf("%v and %v", one, two)
	}
}

func TestIgnoredPaths(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		pattern, name string
		want          bool
	}{
		{"internal/core/dbq/**", "internal/core/dbq/jobs.sql.go", true},
		{"internal/core/dbq/**", "internal/core/dbq/sub/more.go", true},
		{"internal/core/dbq/**", "internal/core/jobs.go", false},
		{"web/src/api/generated.ts", "web/src/api/generated.ts", true},
		{"web/src/api/generated.ts", "web/src/api/client.ts", false},
		{"legacy-*", "legacy-code/deep/copy.py", true},
		{"deep", "legacy-code/deep/copy.py", true},
		{"legacy-code/", "legacy-code/deep/copy.py", true},
		{"legacy-code/deep", "legacy-code/deep/copy.py", true},
		{"legacy-code/deep/", "a/legacy-code/deep/copy.py", true},
		{"legacy-code/deep/", "legacy-code/deep/copy.py", true},
		{"b/c.py", "a/b/c.py", true},
		{"copy.py", "legacy-code/deep/copy.py", true},
		{"legacy", "legacy-code/deep/copy.py", false},
		{"code/deep", "legacy-code/deep/copy.py", false},
		{"legacy-*/", "legacy-code/copy.py", false}, // with a "/" at its end a single name is no pattern
		{" ./a\\b\u00a0", "a/b/c.py", true},
		{"/a", "a/c.py", true},
		{"", "a", false},
		{"/", "a", false},
		{"a*z.py", "a/b/z.py", false}, // no "/" in the pattern: only names are compared
		{"x/a*z.py", "x/a/b/z.py", true},
	} {
		if got := ignored(test.name, []string{"other", test.pattern}); got != test.want {
			t.Errorf("%q ignores %q: %v", test.pattern, test.name, got)
		}
	}
	if ignored("a", nil) {
		t.Error("nothing ignores a")
	}
}

func TestGlob(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		pattern, name string
		want          bool
	}{
		{"*", "", true}, {"", "", true}, {"", "a", false}, {"a", "", false}, {"*", "a/b", true}, {"a*c*e", "abcde", true},
		{"a*c*e", "abcd", false}, {"*ab", "aab", true}, {"a**", "a", true}, {"?", "é", true}, {"?", "/", true}, {"??", "é", false},
		{"[abc]", "b", true}, {"[!abc]", "b", false}, {"[!abc]", "d", true}, {"[a-c]x", "bx", true}, {"[a-c]", "d", false}, {"[a-c]", "c", true},
		{"[]]", "]", true}, {"[!]]", "a", true}, {"[!]]", "]", false}, {"[a", "[a", true}, {"[", "[", true}, {"[a-]", "-", true},
		{"[c-a]", "b", false}, {"[а-я]", "ж", true}, {"A", "a", false}, {"a.c", "abc", false}, {"a\nb*", "a\nbc", true},
		{"[^a]", "b", false}, {"[^a]", "^", true},
	} {
		if got := glob(test.pattern, test.name); got != test.want {
			t.Errorf("%q matches %q: %v", test.pattern, test.name, got)
		}
	}
}

func TestARunWithoutTheShortestCopyIsAnError(t *testing.T) {
	t.Parallel()
	if got := (Gate{}).Run(t.Context(), gate.Input{MinLines: 1}); got.Status != result.Failed || !strings.Contains(got.Detail, "cannot be 1 lines") {
		t.Errorf("%+v", got)
	}
}

func TestNoCopyWithoutNewLines(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("a\nb\n", 10)
	got := duplicates([]gitfiles.File{{Name: "a.py"}, {Name: "b.py"}}, []string{text, text}, nil, 2)
	if len(got) != 0 {
		t.Errorf("%q", got)
	}
}

func TestMatchesThatOverlapAreOneFinding(t *testing.T) {
	t.Parallel()
	source := strings.Join(strings.Fields("a1 a2 a3 a4 a5 a6 a7 a8 a9 a10 a11 a12"), "\n")
	copied := source + "\n" + strings.Join(strings.Fields("a3 a4 a5 a6 a7 a8 a9 a10"), "\n")
	for name, test := range map[string]struct {
		added map[string]gitfiles.LineSet
		want  []string
	}{
		"the copy is new":            {map[string]gitfiles.LineSet{"copy.py": gitfiles.FirstLines(20)}, []string{"copy.py:1-12  duplicates  source.py:1-12"}},
		"its first eleven lines are": {map[string]gitfiles.LineSet{"copy.py": gitfiles.FirstLines(11)}, []string{"copy.py:1-11  duplicates  source.py:1-11"}},
		"nine lines are":             {map[string]gitfiles.LineSet{"copy.py": gitfiles.FirstLines(9)}, nil},
		"both are": {map[string]gitfiles.LineSet{"copy.py": gitfiles.FirstLines(20), "source.py": gitfiles.FirstLines(12)},
			[]string{"copy.py:1-12  duplicates  source.py:1-12", "source.py:1-12  duplicates  copy.py:1-12"}},
	} {
		got := duplicates([]gitfiles.File{{Name: "copy.py"}, {Name: "source.py"}}, []string{copied, source}, test.added, 10)
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

func TestMatchesWithOtherFilesAreOtherFindings(t *testing.T) {
	t.Parallel()
	text := strings.SplitAfter("a1\na2\na3\na4\na5\n", "\n")
	files := []gitfiles.File{{Name: "a.py"}, {Name: "b.py"}, {Name: "c.py"}}
	texts := []string{strings.Join(text, ""), strings.Join(text[:3], ""), strings.Join(text[2:], "")}
	got := duplicates(files, texts, map[string]gitfiles.LineSet{"a.py": gitfiles.FirstLines(5)}, 3)
	if want := []string{"a.py:1-3  duplicates  b.py:1-3", "a.py:3-5  duplicates  c.py:1-3"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestTheOtherPlaceKeepsItsLastLine(t *testing.T) {
	t.Parallel()
	files := []gitfiles.File{{Name: "a.py"}, {Name: "b.py"}}
	texts := []string{"a1\na2\na3\na4\n", "a2\na3\na4\nz1\nz2\nz3\na1\na2\na3\n"}
	got := duplicates(files, texts, map[string]gitfiles.LineSet{"a.py": gitfiles.FirstLines(4)}, 3)
	if want := []string{"a.py:1-4  duplicates  b.py:7-9"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestACopyInTheSameFileMustNotOverlap(t *testing.T) {
	t.Parallel()
	files := []gitfiles.File{{Name: "a.py"}}
	added := map[string]gitfiles.LineSet{"a.py": gitfiles.FirstLines(100)}
	if got := duplicates(files, []string{strings.Repeat("x\n", 19)}, added, 10); len(got) != 0 {
		t.Errorf("%q", got)
	}
	want := []string{"a.py:1-10  duplicates  a.py:11-20", "a.py:11-20  duplicates  a.py:1-10"}
	if got := duplicates(files, []string{strings.Repeat("x\n", 20)}, added, 10); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
