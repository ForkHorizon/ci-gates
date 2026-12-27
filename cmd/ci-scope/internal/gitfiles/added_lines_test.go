// Added lines in the working tree and between commits.
package gitfiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	for _, entry := range os.Environ() { // a hook's GIT_* variables must not reach the temporary repositories
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	for _, name := range []string{"GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME"} { // the developer's own settings
		_ = os.Setenv(name, os.DevNull)
	}
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}

func git(t *testing.T, root string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func all(string) bool { return true }

func TestHunksGiveOnlyTheNewLines(t *testing.T) {
	for diff, want := range map[string][]int{
		"@@ -2,2 +2,3 @@\n-old\n+one\n+two\n+three\n@@ -9 +11,0 @@\n-removed\n":                                {2, 3, 4},
		"diff --git a/s.js b/s.js\n--- a/s.js\n+++ b/s.js\n@@ -1 +1 @@ f()\n-old\n+++counter;\n":               {1},
		"@@ -0,0 +1,2 @@\n+@@ -1 +7 @@\n+a\x0c@@ -1 +9 @@\r@@ -1 +8 @@\n":                                      {1, 2},
		"diff --git a/logo.png b/logo.png\nindex 1..2 100644\nBinary files a/logo.png and b/logo.png differ\n": nil,
	} {
		if got := hunkLines(diff); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", diff, got, want)
		}
	}
}

func TestAddedLinesOfTheWorkingTreeAndOfCommits(t *testing.T) {
	root := t.TempDir()
	body := strings.Repeat("line\n", 20)
	git(t, root, "init", "-q")
	for name, content := range map[string]string{"tracked.py": "old = 1\n", "old name.py": body, "gone.py": "x\n", "latin.js": "// \xe9\n"} {
		write(t, root, name, content)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "base")
	write(t, root, "tracked.py", "old = 1\nnew = 2\n")
	write(t, root, "latin.js", "// \xe9\n// \xff\x0c\n")
	git(t, root, "mv", "old name.py", "new_name.py")
	write(t, root, "new_name.py", body+"extra = 1\n")
	git(t, root, "rm", "-q", "gone.py")
	git(t, root, "add", "new_name.py")
	write(t, root, "untracked.py", "fresh = 3\r\nlast")
	if err := os.Symlink("tracked.py", filepath.Join(root, "link.py")); err != nil {
		t.Fatal(err)
	}
	want := []Added{{Path: "latin.js", Lines: []int{2}}, {Path: "new_name.py", Lines: []int{21}}, {Path: "tracked.py", Lines: []int{2}}, {Path: "untracked.py", Lines: []int{1, 2}, Text: "fresh = 3\r\nlast"}}
	if got, err := AddedLines(t.Context(), root, Changes{}, all); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("working tree: %+v, %v", got, err)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "change")
	want = []Added{want[0], {Path: "link.py", Lines: []int{1}}, want[1], want[2], {Path: "untracked.py", Lines: []int{1, 2}}}
	changes := Changes{Committed: true, Base: "HEAD~1", Head: "HEAD"}
	if got, err := AddedLines(t.Context(), root, changes, all); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("commits: %+v, %v", got, err)
	}
	only := func(path string) bool { return path == "tracked.py" }
	if got, err := AddedLines(t.Context(), root, changes, only); err != nil || !reflect.DeepEqual(got, want[3:4]) {
		t.Errorf("one file: %+v, %v", got, err)
	}
	if _, err := AddedLines(t.Context(), root, Changes{Committed: true, Base: "nowhere", Head: "HEAD"}, all); err == nil {
		t.Error("an unknown commit gives no error")
	}
}
