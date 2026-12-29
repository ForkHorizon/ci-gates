// Which commits are compared, with which base and fixture, and what the stand-ins answer.
package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/comparekit"
)

func (w *world) plan(more ...string) []planned {
	w.t.Helper()
	args := []string{
		"--old-gates", w.path("old"), "--new-bin", w.path("new"), "--history", w.path("history"),
		"--clones", w.path("clones"), "--fixtures", w.path("fixtures"), "--out", w.path("out"),
	}
	o, err := parseRun(append(args, more...), os.Stderr)
	if err != nil {
		w.t.Fatal(err)
	}
	work, err := plan(w.t.Context(), o)
	if err != nil {
		w.t.Fatal(err)
	}
	return work
}

func TestCommitsAndTheirBases(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.git("rev-parse", "origin/main")
	w.git("checkout", "-q", root)
	first, second := w.commit("c.txt", "1"), w.commit("c.txt", "2")
	w.pull(2, first, second)
	w.pull(3, strings.Repeat("0", 40))
	w.pull(4, "--output=x")
	units := func(work []planned) (found []string) {
		for _, one := range work[0].units {
			if one.mode.name == "hook-push" {
				found = append(found, one.head+" on "+one.base)
			}
		}
		return found
	}
	work := w.plan()
	if got := units(work); len(got) != 2 || got[1] != second+" on "+root || work[0].pulls != 2 || len(work[0].left) != 2 || work[0].left[0].reason != "the clone does not have this commit" {
		t.Errorf("%v, left %v", got, work[0].left)
	}
	if got := units(w.plan("--commits", "all", "--pr", "2")); !slices.Equal(got, []string{first + " on " + root, second + " on " + root}) {
		t.Errorf("all: %v", got)
	}
	if got := units(w.plan("--commit", first)); !slices.Equal(got, []string{first + " on " + root}) {
		t.Errorf("one: %v", got)
	}
	if got := units(w.plan("--commits", "all", "--limit", "2")); len(got) != 2 {
		t.Errorf("limit: %v", got)
	}
	w.git("update-ref", "refs/remotes/origin/main", second) // merged as it is: the branch has the head
	if got := units(w.plan("--pr", "2")); !slices.Equal(got, []string{second + " on " + root}) {
		t.Errorf("merged: %v", got)
	}
	w.git("update-ref", "-d", "refs/remotes/origin/main")
	if got := units(w.plan("--pr", "2")); !slices.Equal(got, []string{second + " on " + root}) {
		t.Errorf("the base branch is gone: %v", got)
	}
}

func TestRepositoriesThatCannotBeComparedSayWhy(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, name := range []string{"alone", "cloneless"} {
		w.write("history/"+name+".jsonl", w.pulls[0], 0o600)
	}
	if err := os.CopyFS(w.path("fixtures/cloneless"), os.DirFS(w.path("fixtures/demo"))); err != nil {
		t.Fatal(err)
	}
	work := w.plan()
	if len(work) != 3 || !strings.Contains(work[0].reason, "no fixtures") || work[1].reason != "no clone" || work[2].reason != "" {
		t.Errorf("%+v", work)
	}
	if code, stderr := w.start(t.Context(), "--repo", "unknown"); code != 2 || !strings.Contains(stderr, "no history of unknown") {
		t.Errorf("exit %d, %s", code, stderr)
	}
}

func TestFixtureVariants(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.fixture(`{"version": 7}`, `{"files": [{"path": "gone.toml", "fingerprint": "g"}, {"path": "a.txt", "fingerprint": "f"}]}`)
	if work := w.plan("--inject", "test-edit-approved")[0]; len(work.units) != 0 || len(work.left) != 1 {
		t.Errorf("a pull request without an edited test: %+v", work)
	}
	head := w.commit("tests/a_test.txt", "second\r\n")
	w.git("update-ref", "refs/remotes/origin/main", "HEAD~1")
	w.pull(2, head)
	work := w.plan("--inject", "test-edit-approved", "--limit", "1")[0]
	want := compact(map[string]any{"approved": []any{map[string]any{"path": "tests/a_test.txt", "fingerprint": comparekit.Fingerprint("tests/a_test.txt", "second\n")}}})
	if len(work.units) != len(modes) || compact(work.units[0].known.approved) != want {
		t.Errorf("%+v, not %s", work, want)
	}
	known := w.plan("--inject", "protected-file-approved", "--limit", "1")[0].units[0].known
	want = compact(map[string]any{
		"approved": []any{map[string]any{"path": "a.txt", "fingerprint": comparekit.Fingerprint("a.txt", "one\n")}},
		"baseline": map[string]any{"files": []any{
			map[string]any{"path": "gone.toml", "fingerprint": "g"}, map[string]any{"path": "a.txt", "fingerprint": strings.Repeat("0", 64)},
		}},
	})
	if compact(known.baseline) != want {
		t.Errorf("%s, not %s", compact(known.baseline), want)
	}
	w.fixture(`{"version": 7}`, `{"files": []}`)
	known = w.plan("--inject", "protected-file-approved", "--limit", "1")[0].units[0].known
	want = compact(map[string]any{
		"approved": []any{map[string]any{"path": "a.txt", "fingerprint": comparekit.Fingerprint("a.txt", "one\n")}},
		"baseline": map[string]any{"files": []any{map[string]any{"path": "a.txt", "fingerprint": strings.Repeat("0", 64)}}},
	})
	if compact(known.baseline) != want {
		t.Errorf("an empty baseline: %s, not %s", compact(known.baseline), want)
	}
	w.write("fixtures/demo/baseline.json", `{"baseline": null, "approved": []}`, 0o600)
	known = w.plan("--inject", "protected-file-approved", "--limit", "1")[0].units[0].known
	if compact(known.baseline) != want {
		t.Errorf("no baseline: %s, not %s", compact(known.baseline), want)
	}
}
