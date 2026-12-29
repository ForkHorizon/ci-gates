// What the sides see of the project, and that neither changes the clone, the other side or a later comparison.
package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// result ends a script with a detail of its own.
const result = `
echo "CI Scope: PASSED"
echo '{"results": [{"id": "alpha", "status": "passed", "detail": "'"$seen"'"}], "configVersion": 7}'
`

// changeOf shows what a run path sees as the change: the base is its own for a local run and given for a pull request.
const changeOf = `
base=$(git merge-base HEAD origin/main)
while [ $# -gt 0 ]; do [ "$1" = --base ] && base=$2; shift; done
seen=$(git diff --name-only "$base"; git diff --cached --name-only "$base")
seen="$base $(echo $seen)"
`

func TestEveryModeSeesTheChangeOfAMergedPull(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(w *world, head string){
		"fast-forward": func(w *world, head string) { w.git("update-ref", "refs/remotes/origin/main", head) },
		"merge commit": func(w *world, head string) {
			w.git("checkout", "-q", "origin/main")
			w.commit("later.txt", "x")
			w.git("merge", "-q", "--no-ff", "-m", "merge", head)
			w.git("update-ref", "refs/remotes/origin/main", "HEAD")
		},
		"another base branch": func(w *world, head string) {
			w.git("update-ref", "refs/remotes/origin/develop", "origin/main")
			w.git("update-ref", "refs/remotes/origin/main", head)
			w.write("history/demo.jsonl", strings.Replace(w.pulls[0], `"baseRefName": "main"`, `"baseRefName": "develop"`, 1), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			root, head := w.git("rev-parse", "origin/main"), w.git("rev-parse", "HEAD")
			prepare(w, head)
			w.sides(changeOf+result, "seen=nothing\n"+result)
			_, _, found := w.run()
			if len(found) != len(modes) {
				t.Fatalf("%+v", found)
			}
			for _, one := range found {
				if !strings.HasPrefix(one.Old[0], root+" tests/a_test.txt") || one.Base != root {
					t.Errorf("%s: base %s, saw %q", one.Mode, one.Base, one.Old[0])
				}
			}
		})
	}
}

func TestASideCannotChangeTheCloneOrTheOtherSide(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.git("tag", "mine")
	writes := `
seen="$(git config --get core.hooksPath) $(git tag) $(git branch --list) $(git stash list) $(git rev-parse origin/main) $(git rev-list --all --count)"
seen=$(echo $seen)
git config core.hooksPath .githooks && git tag left && git branch left && git update-ref refs/remotes/origin/main HEAD || exit 9
echo x > new.txt; git add new.txt && git -c user.name=t -c user.email=t@t commit -qm new && git gc -q --prune=now || exit 9
`
	w.sides(writes+result, writes+result)
	before := w.state()
	if code, summary, found := w.run(); code != 0 {
		t.Errorf("the new side sees the old one: exit %d, %+v\n%s", code, found, summary)
	}
	if after := w.state(); after != before {
		t.Errorf("the clone was\n%s\nand is\n%s", before, after)
	}
}

func TestWhatASideLeavesRunningIsKilledAndAnError(t *testing.T) {
	t.Parallel()
	for name, script := range map[string]string{
		"a stand-in":        `nohup cargo test >/dev/null 2>&1 </dev/null`,
		"a loop":            `(for i in $(seq 200); do sleep 0.2; cargo late; echo x > late.txt; done) >/dev/null 2>&1 </dev/null`,
		"output in the tmp": `exec >"$TMPDIR/out" 2>&1 </dev/null; cd /; exec sleep 600`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			// As both run paths start a command: in a session of its own. The sleep is long enough to be seen in.
			session := `perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV' /bin/sh -c '` + script + "' &\nsleep 2\n"
			after := "sleep 1\nseen=$(git status --porcelain; ls \"$TMPDIR\")\n" + result
			w.sides(session+"kill -9 $$", after)
			code, summary, found := w.run("--mode", "hook-push", "--inject", "tests-hang")
			if code != 1 || len(found) != 0 || !strings.Contains(summary, "old side: sh ended with exit -9 and left processes behind") {
				t.Errorf("exit %d, %+v\n%s", code, found, summary)
			}
			w.sides(after, session+result)
			if code, summary, _ = w.run("--mode", "hook-push", "--inject", "tests-hang"); code != 1 || !strings.Contains(summary, "new side: new ended with exit 0 and left") {
				t.Errorf("exit %d\n%s", code, summary)
			}
		})
	}
}

func TestASurvivorInTheGroupOfTheSideIsAnError(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for script, want := range map[string]string{
		"sleep 600 >/dev/null 2>&1 </dev/null &\nsleep 2\n": "new side: new ended with exit 0 and left processes behind, which are killed now",
		// Started at the very end, away from the folder: nothing but the group shows it.
		"(cd / && exec sleep 600) >/dev/null 2>&1 </dev/null &\n": "new side: new ended with exit 0 and left processes behind, which are killed now",
	} {
		w.sides("seen=x\n"+result, "seen=x\n"+changed(t, result, "\necho '{", "\n"+script+"echo '{"))
		if code, summary, found := w.run("--mode", "manual-push"); code != 1 || len(found) != 0 || !strings.Contains(summary, want) {
			t.Errorf("%q: exit %d, %+v\n%s", script, code, found, summary)
		}
	}
}

// The first commit is compared before the tool is stopped in the second one.
func TestAStoppedToolKeepsWhatItHas(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.pull(2, w.commit("b.txt", "second"))
	stopAt := `[ -e b.txt ] && { touch ` + w.path("started") + "; " + w.recorded("pids") + "; }\n"
	w.sides("seen=old\n"+result, stopAt+"seen=new\n"+result)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	saved := ""
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(w.path("started")); err == nil {
				raw, _ := os.ReadFile(w.path("out/" + differencesFile))
				saved = string(raw)
				stop()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	code, stderr := w.start(ctx, "--mode", "hook-push")
	if code != 2 || !strings.Contains(stderr, "context canceled") {
		t.Errorf("exit %d, %s", code, stderr)
	}
	if found := w.records("out/differences.jsonl"); len(found) != 1 || found[0].Pull != 1 || saved != w.read("out/differences.jsonl") {
		t.Errorf("%+v, before the stop %q", found, saved)
	}
	if summary := w.read("out/summary.md"); !strings.Contains(summary, "\nPARTIAL, only 1 of 2 runs finished: 1 runs compared, 1 unexplained differences, 0 errors.") {
		t.Error(summary)
	}
	w.noneRuns("pids")
}

func TestAWorkerThatCannotStartLosesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.pull(2, w.commit("b.txt", "second"))
	o := options{jobs: 2, oldGates: w.path("old"), newBin: w.path("new"), python: "/bin/sh", out: w.path("out"), timeout: time.Hour, clones: w.path("clones"), fixtures: w.path("fixtures"), history: w.path("history"), commits: "last"}
	stubs, err := loadStubs("")
	if err != nil {
		t.Fatal(err)
	}
	m, err := newMachine(o, stubs)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = removeAll(m.work) }()
	if err := os.WriteFile(m.work+"/000001", nil, 0o600); err != nil { // in the way of the second worker
		t.Fatal(err)
	}
	work, err := plan(t.Context(), o)
	if err != nil || len(work[0].units) != 2*len(modes) {
		t.Fatalf("%v %+v", err, work)
	}
	if err := os.MkdirAll(o.out, 0o700); err != nil {
		t.Fatal(err)
	}
	r := report{options: o, work: work, units: work[0].units, outcomes: make([]outcome, len(work[0].units))}
	if err := r.begin(); err != nil {
		t.Fatal(err)
	}
	if err := m.all(t.Context(), r, os.Stderr); err == nil {
		t.Error("the failure is not reported")
	}
	for at, got := range r.outcomes {
		if !got.done || got.err != "" {
			t.Errorf("%s: %+v", r.units[at], got)
		}
	}
}
