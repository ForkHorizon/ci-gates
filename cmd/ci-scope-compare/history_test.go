// Commits that cannot be compared, and what must not depend on where or how often the tool runs.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// GitHub's list may have only the last commits of a pull request: the first of them does not follow the base.
func TestALongPullHasNoGuessedBase(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.git("rev-parse", "origin/main")
	w.git("checkout", "-q", root)
	w.commit("c.txt", "1")
	second, third := w.commit("c.txt", "2"), w.commit("c.txt", "3")
	w.pulls = nil
	w.pull(9, second, third)
	w.write("history/demo.jsonl", strings.Replace(w.pulls[0], `"commits": {`, `"commits": {"totalCount": 3, `, 1), 0o600)
	if work := w.plan()[0]; len(work.units) == 0 || work.units[0].base != root {
		t.Errorf("open: %+v", work)
	}
	w.git("update-ref", "refs/remotes/origin/main", third)
	if work := w.plan()[0]; len(work.units) != 0 || len(work.left) != 1 || work.left[0].reason != "no base commit found" {
		t.Errorf("fast-forward: %+v", work)
	}
	w.git("checkout", "-q", root)
	w.git("merge", "-q", "--no-ff", "-m", "merge", third)
	w.git("update-ref", "refs/remotes/origin/main", "HEAD")
	if work := w.plan()[0]; len(work.units) == 0 || work.units[0].base != root {
		t.Errorf("merge commit: %+v", work)
	}
}

// Both run paths take the merge base, so a base that is no ancestor of the head would not be the one they use.
func TestABaseIsAnAncestorOfTheHead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.git("rev-parse", "origin/main")
	w.git("checkout", "-q", root)
	w.commit("other.txt", "1")
	unrelated := w.commit("other.txt", "2")
	w.git("checkout", "-q", root)
	w.pulls = nil
	w.pull(9, unrelated, w.commit("c.txt", "1"))
	w.git("update-ref", "-d", "refs/remotes/origin/main")
	if work := w.plan()[0]; len(work.units) != 0 || len(work.left) != 1 || work.left[0].reason != "no base commit found" {
		t.Errorf("%+v", work)
	}
}

func TestWhatIsNotComparedStandsOnTop(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.pull(2, strings.Repeat("1", 40))
	w.pull(3, strings.Repeat("2", 40))
	w.write("history/other.jsonl", w.pulls[0], 0o600)
	code, summary, found := w.run()
	want := "0 errors; 3 commits of 3 pull requests NOT compared (no fixtures: not connected or not recorded: 1; the clone does not have this commit: 2)."
	if code != 0 || len(found) != 0 || !strings.Contains(strings.Join(strings.SplitN(summary, "\n", 4)[:3], "\n"), want) {
		t.Errorf("exit %d\n%s", code, summary)
	}
}

func TestPathsHaveOneLengthAndTheReproduceCommandRunsAnywhere(t *testing.T) {
	w := newWorld(t)
	w.write("bin/mypython", "#!/bin/sh\nexec /bin/sh \"$@\"\n", 0o700)
	w.sides("seen=old$PWD\n"+result, "seen=new\n"+result)
	lengths := map[int]bool{}
	shape := regexp.MustCompile(`ci-scope-compare-[0-9a-f]{16}$`)
	for range 200 {
		m, err := newMachine(options{newBin: w.path("new"), oldGates: w.path("old")}, stubRules{})
		if err != nil {
			t.Fatal(err)
		}
		lengths[len(m.work)] = true
		if err := os.Remove(m.work); err != nil || !shape.MatchString(m.work) {
			t.Errorf("%v: %s", err, m.work)
		}
	}
	if len(lengths) != 1 {
		t.Errorf("lengths %v", lengths)
	}

	t.Chdir(w.folder)
	_, _, found := w.run("--mode", "hook-push", "--python", "bin/mypython")
	if len(found) != 1 || !strings.Contains(found[0].Reproduce, "--python "+quote(real(t, w.path("bin/mypython")))) {
		t.Fatalf("%+v", found)
	}
	command := exec.Command("/bin/sh", "-c", found[0].Reproduce)
	command.Dir = "/"
	if output, err := command.CombinedOutput(); err == nil || err.(*exec.ExitError).ExitCode() != 1 {
		t.Errorf("%v: %s", err, output)
	}
}

// real is the path as os.Getwd gives it after t.Chdir.
func real(t *testing.T, path string) string {
	t.Helper()
	folder, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(folder, "bin", filepath.Base(path))
}

// A base branch that is gone: the parent of the first commit is wrong for a pull request that merged the branch in.
func TestTheBaseFitsTheSizeOfTheChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.git("rev-parse", "origin/main")
	w.git("checkout", "-q", root)
	first := w.commit("mine.txt", "1")
	w.git("checkout", "-q", root)
	theirs := w.commit("theirs.txt", "1")
	w.git("checkout", "-q", first)
	w.git("merge", "-q", "--no-ff", "-m", "sync", theirs)
	head := w.git("rev-parse", "HEAD")
	w.git("update-ref", "-d", "refs/remotes/origin/main")
	files := func(count, total string) planned {
		w.pulls = nil
		w.pull(9, first, head)
		w.write("history/demo.jsonl", strings.Replace(w.pulls[0], `"commits": {`, count+`"commits": {"totalCount": `+total+`, `, 1), 0o600)
		return w.plan("--mode", "manual-push", "--commits", "all")[0]
	}
	if work := files("", "2"); len(work.units) != 0 || work.left[0].reason != "no base commit found" {
		t.Errorf("without a count this is a guess: %+v", work)
	}
	if work := files(`"changedFiles": 1, `, "2"); len(work.units) != 0 || work.left[0].reason != "no base commit gives the 1 changed files that GitHub counts" {
		t.Errorf("the parent of the first commit has files of the branch: %+v", work)
	}
	if work := files(`"changedFiles": 0, `, "2"); len(work.units) != 0 || work.left[0].reason != "the pull request changes no file" {
		t.Errorf("%+v", work)
	}
	if work := files(`"changedFiles": 2, `, "2"); len(work.units) != 2 || work.units[1].base != root { // as big as GitHub says
		t.Errorf("%+v", work)
	}
	w.git("checkout", "-q", theirs)
	w.git("merge", "-q", "--no-ff", "-m", "merged", head)
	w.git("update-ref", "refs/remotes/origin/kept", "HEAD")
	work := files(`"changedFiles": 1, `, "62")
	if len(work.units) != 2 || work.units[0].base != root || work.units[1].head != head || work.units[1].base != theirs {
		t.Errorf("the merge is on another branch: %+v", work)
	}
	if err := os.Rename(w.path("fixtures/demo"), w.path("fixtures/away")); err != nil {
		t.Fatal(err)
	}
	if got := (report{work: w.plan("--commits", "all")}).summary(""); !strings.Contains(got, "| all 62 commits: no fixtures") {
		t.Error(got)
	}
	if got := (report{work: []planned{work}}).summary(""); !strings.Contains(got, "| 60 commits, listed below |") {
		t.Error(got)
	}
	if got := (report{work: []planned{work}}).missing(); !strings.HasPrefix(got, "60 commits of 1 pull requests NOT compared (") || !strings.Contains(got, "the history does not name the commit: 60") {
		t.Error(got)
	}
}

// A disk without room ends the write; the file that is there must stay.
func TestAReportThatCannotBeWrittenKeepsTheOldOne(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/differences.jsonl"
	if err := os.WriteFile(path, []byte("found\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/full-or-none/x", path+".new"); err != nil {
		t.Fatal(err)
	}
	if err := replace(path, "sorted\n"); err == nil {
		t.Error("no error")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "found\n" {
		t.Errorf("%v: %q", err, raw)
	}
}
