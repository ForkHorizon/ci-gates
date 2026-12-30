// Renames that git pairs with the base in another way than with HEAD.
package testprotection

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// Nothing about the rename of tests/a.py is committed.
func TestARenameThatPairsAnotherWayWithTheBaseIsToldOnce(t *testing.T) {
	t.Parallel()
	const lines, uncommitted = "1\n2\n3\n4\n5\n6\n", "existing test file was "
	for _, test := range []struct {
		name          string
		base, commits map[string]string
		gone          string // in a commit of the branch
		to            string // where tests/a.py goes, on disk
		want          []Finding
	}{
		{"over a new test", nil, map[string]string{"tests/b.py": "b\n"}, "", "tests/b.py", []Finding{
			{"high", "tests/a.py", "test-deleted", uncommitted + "deleted"},
			{"high", "tests/b.py", "test-modified", "existing test file has removed or changed lines"}}},
		{"after it grew", nil, map[string]string{"tests/a.py": lines + strings.Repeat("more\n", 40)}, "", "tests/n.py", []Finding{
			{"high", "tests/a.py", "test-renamed", uncommitted + "renamed to tests/n.py"}}},
		{"to the place of one that is gone", map[string]string{"tests/b.py": "b\n"}, nil, "tests/b.py", "tests/b.py", []Finding{
			{"high", "tests/a.py", "test-renamed", uncommitted + "renamed to tests/b.py"},
			{"high", "tests/b.py", "test-modified", "existing test file has removed or changed lines" + committedBefore}}},
	} {
		files := map[string]string{"tests/a.py": lines}
		maps.Copy(files, test.base)
		r := newRepo(t, files)
		for path, content := range test.commits {
			r.write(path, content)
		}
		if test.gone != "" {
			r.remove(test.gone)
		}
		r.commit()
		r.git("mv", "-f", "tests/a.py", test.to)
		if findings, _ := r.scan(r.sinceBase()); !slices.Equal(findings, test.want) {
			t.Errorf("%s: %+v", test.name, findings)
		}
	}
}
