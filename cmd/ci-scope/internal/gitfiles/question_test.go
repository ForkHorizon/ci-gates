// The answers of git about the changes of a run, and what happens when it fails.
package gitfiles

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// lineNumbers are the lines of a set up to 99.
func lineNumbers(set LineSet) (found []int) {
	for line := range 100 {
		if set.Has(line) {
			found = append(found, line)
		}
	}
	return found
}

var lastCommit = Changes{Committed: true, Base: "HEAD~1", Head: "HEAD"}

func wantAdded(t *testing.T, project *Project, want map[string][]int) {
	t.Helper()
	added, err := project.Added()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]int{}
	for name, set := range added {
		got[name] = lineNumbers(set)
	}
	if !maps.EqualFunc(got, want, func(a, b []int) bool { return slices.Equal(a, b) }) {
		t.Errorf("added %v, want %v", got, want)
	}
}

func TestAddedLinesOfTheWorkingTree(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	body := strings.Repeat("line\n", 20)
	commit(t, root, map[string]string{"tracked.py": "old = 1\n", "old_name.py": body, "gone.py": "x\n", "becomes_link.py": "x\n", "less.py": "a\nb\n"})
	write(t, root, "tracked.py", "old = 1\nnew = 2\n")
	write(t, root, "less.py", "a\n")
	write(t, root, "untracked.py", "a\u2028b\r\nc\x1cd")
	git(t, root, "mv", "old_name.py", "new_name.py")
	if err := os.Remove(filepath.Join(root, "gone.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tracked.py", filepath.Join(root, "link.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "becomes_link.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tracked.py", filepath.Join(root, "becomes_link.py")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "with\rreturn.py", "a\n") // Python read the name with "\n" and found no such file
	// The base of a local run is not looked at: only what is not committed is new.
	git(t, root, "config", "diff.external", "true") // prints nothing
	git(t, root, "config", "diff.renames", "false")
	project := NewProject(t.Context(), root, nil, Changes{Base: "no such commit"})
	want := map[string][]int{"tracked.py": {2}, "less.py": nil, "new_name.py": nil, "untracked.py": {1, 2, 3, 4}}
	wantAdded(t, project, want)
	added, _ := project.Added()
	if !added["new_name.py"].Empty() || !added["less.py"].Empty() || !added["nobody.py"].Empty() || added["untracked.py"].Empty() {
		t.Errorf("empty is wrong in %v", added)
	}
	write(t, root, "new_name.py", body+"extra = 1\n")
	git(t, root, "add", "new_name.py")
	want["new_name.py"] = []int{21}
	wantAdded(t, NewProject(t.Context(), root, nil, Changes{}), want)
}

// TestAPathIsAPatternForGit: as in Python, so i.ts also counts as a part of [id].ts.
func TestAPathIsAPatternForGit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	commit(t, root, map[string]string{"[id].ts": "a\nb\n", "i.ts": "a\nb\n"})
	commit(t, root, map[string]string{"[id].ts": "a\nb\nc\n", "i.ts": "x\na\nb\n"})
	wantAdded(t, NewProject(t.Context(), root, nil, lastCommit), map[string][]int{"[id].ts": {1, 3}, "i.ts": {1}})
}

// TestKnownDefectsAreKept has today's wrong answers, which later tasks change on purpose.
func TestKnownDefectsAreKept(t *testing.T) {
	t.Parallel()
	t.Run("0202 a -diff attribute hides every added line", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		commit(t, root, map[string]string{"x.ts": "a\n"})
		commit(t, root, map[string]string{"x.ts": "a\nb\n", ".gitattributes": "*.ts -diff\n"})
		wantAdded(t, NewProject(t.Context(), root, nil, lastCommit), map[string][]int{"x.ts": nil, ".gitattributes": {1}})
	})
	t.Run("0203 the lines are under the other spelling", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		commit(t, root, nil)
		index(t, root, "SRC/x.ts", "a\n")
		git(t, root, "commit", "-qm", "base")
		index(t, root, "src/x.ts", "a\nb\n")
		git(t, root, "commit", "-qm", "made on Linux")
		git(t, root, "checkout", "-q", "--force", "--detach", "HEAD")
		if _, err := os.Stat(filepath.Join(root, "sRc/x.ts")); err != nil {
			t.Skip("this disk tells upper and lower case apart") // allow-skip: needs a disk that ignores case, as on a Mac
		}
		project := NewProject(t.Context(), root, nil, lastCommit)
		added, err := project.Added()
		if err != nil {
			t.Fatal(err)
		}
		files, err := project.Files()
		if err != nil || len(files) != 1 {
			t.Fatalf("files %v, error %v", files, err)
		}
		if files[0].Name != "SRC/x.ts" || !added["SRC/x.ts"].Empty() || added["src/x.ts"].Empty() {
			t.Errorf("files %v, added %v: is #0203 fixed?", files, added)
		}
	})
}

func TestNewFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	commit(t, root, map[string]string{"old.py": "a\n", ".gitignore": "ignored.py\n"})
	commit(t, root, map[string]string{"old.py": "b\n", "added.py": "a\n"})
	write(t, root, "untracked.py", "")
	write(t, root, "ignored.py", "")
	for name, test := range map[string]struct {
		changes Changes
		want    []string
	}{
		"committed": {lastCommit, []string{"added.py"}},
		"worktree":  {Changes{Base: "HEAD~1", Head: "HEAD"}, []string{"untracked.py"}},
	} {
		found, err := NewProject(t.Context(), root, nil, test.changes).New()
		if got := slices.Sorted(maps.Keys(found)); err != nil || !slices.Equal(got, test.want) {
			t.Errorf("%s: %q and error %v, want %q", name, got, err, test.want)
		}
	}
}

// TestGitThatFailsIsAnError: no added lines and no new files would be a pass.
func TestGitThatFailsIsAnError(t *testing.T) {
	t.Parallel()
	empty, odd := t.TempDir(), t.TempDir()
	git(t, empty, "init", "-q")
	commit(t, odd, map[string]string{"a.py": "a\n"})
	commit(t, odd, map[string]string{"a.py": "a\n\xe9t\xe9\n"})
	for name, test := range map[string]struct {
		root    string
		changes Changes
		want    string
		onlyNew bool
	}{
		"no commit yet":            {root: empty, want: "HEAD"},
		"no repository":            {root: t.TempDir(), want: "ot a git repository"},
		"unknown commit":           {root: odd, changes: Changes{Committed: true, Base: "gone", Head: "HEAD"}, want: "gone...HEAD"},
		"no base":                  {root: odd, changes: Changes{Committed: true, Head: "HEAD"}, want: "the commits to compare are not known"},
		"a base that is an option": {root: odd, changes: Changes{Committed: true, Base: "--output=" + filepath.Join(t.TempDir(), "o"), Head: "HEAD"}, want: "the commits to compare are not known"},
		"no head":                  {root: odd, changes: Changes{Committed: true, Base: "HEAD~1"}, want: "the commits to compare are not known"},
		"a diff in another set":    {root: odd, changes: lastCommit, want: "git diff a.py printed text that is not UTF-8", onlyNew: true},
	} {
		project := NewProject(t.Context(), test.root, []string{"a.py"}, test.changes)
		if added, err := project.Added(); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: added %v and error %v", name, added, err)
		}
		if found, err := project.New(); test.onlyNew != (err == nil) {
			t.Errorf("%s: new %v and error %v", name, found, err)
		}
	}
	if files, err := NewProject(t.Context(), t.TempDir(), nil, Changes{}).Files(); err == nil {
		t.Errorf("files %v and no error", files)
	}
}

func TestAnswersOfGitThatAreCutShort(t *testing.T) { // changes PATH, so not parallel
	folder := t.TempDir()
	for name, test := range map[string]struct {
		output string
		ask    func(*Project) error
	}{
		"the list":       {`a.py\0b.p`, func(p *Project) error { _, err := p.Files(); return err }},
		"a changed file": {`M\0`, func(p *Project) error { _, err := p.Added(); return err }},
		"no end":         {`M\0a.p`, func(p *Project) error { _, err := p.Added(); return err }},
		"a renamed file": {`R100\0a.py\0`, func(p *Project) error { _, err := p.Added(); return err }},
	} {
		if err := os.WriteFile(folder+"/git", []byte("#!/bin/sh\nprintf '"+test.output+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", folder+":/usr/bin:/bin")
		if err := test.ask(NewProject(t.Context(), folder, nil, lastCommit)); err == nil || !strings.Contains(err.Error(), "cut short") {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

// TestTheIndexOfAHookIsNotUsed is `git mv old.py new.py; git commit other.py` as its hook sees it: git gives the hook another index, which
// does not have the new name.
func TestTheIndexOfAHookIsNotUsed(t *testing.T) { // changes the environment, so not parallel
	root := t.TempDir()
	commit(t, root, map[string]string{"old.py": "a\nb\nc\n"})
	index := filepath.Join(t.TempDir(), "next-index")
	raw, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "mv", "old.py", "new.py")
	t.Setenv("GIT_INDEX_FILE", index)
	t.Setenv("GIT_DIR", filepath.Join(root, "nowhere"))
	wantAdded(t, NewProject(t.Context(), root, []string{"new.py"}, Changes{}), map[string][]int{"new.py": nil})
}

// TestTheListOfUntrackedFilesFails: without it new files would count as old ones.
func TestTheListOfUntrackedFilesFails(t *testing.T) { // changes PATH, so not parallel
	root, bin := t.TempDir(), t.TempDir()
	commit(t, root, map[string]string{"a.py": "a\n"})
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$*\" in *--others*) echo broken >&2; exit 1;; esac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	project := NewProject(t.Context(), root, []string{"a.py"}, Changes{})
	if found, err := project.New(); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("new %v and error %v", found, err)
	}
	if added, err := project.Added(); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("added %v and error %v", added, err)
	}
}

func TestGitThatHangsIsStopped(t *testing.T) { // changes PATH, so not parallel
	folder := t.TempDir()
	if err := os.WriteFile(folder+"/git", []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder+":/usr/bin:/bin")
	asked := question{ctx: t.Context(), root: folder, limit: 100 * time.Millisecond}
	if output, err := asked.git("diff"); err == nil || err.Error() != "git diff did not end in 100ms" {
		t.Errorf("%q and error %v", output, err)
	}
}
