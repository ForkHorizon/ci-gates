// The files and changes of a run as the ported gates see them.
package gitfiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// commit makes a repository with these files in its first commit, or commits everything in one that is there.
func commit(t *testing.T, root string, files map[string]string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		git(t, root, "init", "-q")
	}
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, root, name, text)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "change")
}

// index adds a file to git only, as a commit made on Linux has it. The name goes through stdin: on a Mac git composes
// the letters of its arguments.
func index(t *testing.T, root, name, text string) {
	t.Helper()
	command := exec.Command("git", "-C", root, "hash-object", "-w", "--stdin")
	command.Stdin = strings.NewReader(text)
	id, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	command = exec.Command("git", "-C", root, "update-index", "-z", "--index-info")
	command.Stdin = strings.NewReader("100644 " + strings.TrimSpace(string(id)) + "\t" + name + "\x00")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
}

func TestAConflictIsListedOnceAndNoFileIsFine(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	commit(t, root, map[string]string{"source.py": "a\n", ".gitignore": ""})
	command := exec.Command("git", "-C", root, "rev-parse", "HEAD:source.py")
	id, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	stages := "0 " + strings.Repeat("0", 40) + "\tsource.py\n"
	for _, stage := range []string{"1", "2", "3"} {
		stages += "100644 " + strings.TrimSpace(string(id)) + " " + stage + "\tsource.py\n"
	}
	command = exec.Command("git", "-C", root, "update-index", "--index-info")
	command.Stdin = strings.NewReader(stages)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	files, err := NewProject(t.Context(), root, nil, Changes{}).Files()
	if want := []File{{".gitignore", ".gitignore"}, {"source.py", "source.py"}}; err != nil || !slices.Equal(files, want) {
		t.Errorf("%v and error %v, want %v", files, err, want)
	}
	bare := t.TempDir()
	git(t, bare, "init", "-q")
	if files, err := NewProject(t.Context(), bare, nil, Changes{}).Files(); err != nil || len(files) != 0 {
		t.Errorf("an empty repository: %v and error %v", files, err)
	}
}

func TestFileNames(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"a.TS": ".ts", "x/.ts": "", "..ts": "", ".a.ts": ".ts", "a..ts": ".ts", "a.b/c": "", "a.d.ts": ".ts", "Makefile": "",
	} {
		if got := (File{Name: "wrong.py", Disk: name}).Ext(); got != want {
			t.Errorf("%s has the ending %q, want %q", name, got, want)
		}
	}
	folders := []string{"build", "test"}
	for name, want := range map[string]bool{
		"build/x": true, "a/test/b/x": true, "build": false, "a/build": false, "Build/x": false, "build.d/x": false, "rebuild/x": false,
	} {
		if got := (File{Name: "build/wrong", Disk: name}).Below(folders); got != want {
			t.Errorf("%s is below: %v", name, got)
		}
	}
}

func TestRegularFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	write(t, outside, "x.py", "")
	for _, folder := range []string{"real/deep", "shut"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a.py", "real/deep/x.py", "shut/x.py"} {
		write(t, root, name, "")
	}
	for name, target := range map[string]string{"link.py": "a.py", "linked": outside, "real/loop": "loop", "real/in": "deep"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	project := NewProject(t.Context(), root, nil, Changes{})
	regular := func(names ...string) ([]File, error) {
		var files []File
		for _, name := range names {
			files = append(files, File{name, name})
		}
		return project.Regular(files)
	}
	files, err := regular("a.py", "link.py", "linked/x.py", "real/in/x.py", "real/loop/x.py", "real/deep", "real/deep/x.py", "gone/x.py", "a.py/x")
	if want := []File{{"a.py", "a.py"}, {"real/deep/x.py", "real/deep/x.py"}}; err != nil || !slices.Equal(files, want) {
		t.Errorf("%v and error %v, want %v", files, err, want)
	}
	shut := filepath.Join(root, "shut")
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o700) }) // or the folder of the test cannot be deleted
	if files, err := regular("shut/x.py"); err == nil && os.Getuid() != 0 {
		t.Errorf("a file nobody can look at: %v and no error", files)
	}
}

func TestDecomposedNamesAreTheirOwnFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	commit(t, root, nil)
	git(t, root, "config", "core.precomposeunicode", "true") // the default of git init on a Mac
	const name = "cafe\u0301/cafe\u0301.py"
	index(t, root, name, "a\n")
	git(t, root, "commit", "-qm", "made on Linux")
	git(t, root, "checkout", "-q", "--force", "--detach", "HEAD")
	project := NewProject(t.Context(), root, nil, Changes{})
	files, err := project.Files()
	if err != nil {
		t.Fatal(err)
	}
	found, err := project.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if _, isNew := found[file.Name]; isNew {
			t.Errorf("%q is new, though nothing was changed; the files are %q", file.Name, files)
		}
	}
}

// TestAFolderOfManyFilesIsFast: with every name compared with every other this takes minutes.
func TestAFolderOfManyFilesIsFast(t *testing.T) {
	t.Parallel()
	many := folder{names: map[string]struct{}{}}
	for number := range 200_000 {
		many.names["file"+strconv.Itoa(number)] = struct{}{}
	}
	started := time.Now()
	for name := range many.names {
		if got := many.spelling("nowhere", name); got != name {
			t.Fatalf("%s is spelled %s", name, got)
		}
		if time.Since(started) > 10*time.Second {
			t.Fatal("it takes too long")
		}
	}
}
