// The whole tool on two run paths that are shell scripts.
package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func changed(t *testing.T, script, from, to string) string {
	t.Helper()
	if strings.Count(script, from) != 1 {
		t.Fatalf("%q is not there once", from)
	}
	return strings.Replace(script, from, to, 1)
}

func TestTwoEqualRunPathsHaveNoDifference(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	code, summary, found := w.run()
	if code != 0 || len(found) != 0 || !strings.Contains(summary, "4 runs compared, 0 unexplained differences, 0 errors.") {
		t.Errorf("exit %d, %v\n%s", code, found, summary)
	}
	for _, row := range []string{"| (run) | 1 / 0 / 0 / 0 | 1 / 0 / 0 / 0 | 1 / 0 / 0 / 0 | 1 / 0 / 0 / 0 |", "| demo | 1 | 1 | 4 |  |"} {
		if !strings.Contains(summary, row) {
			t.Errorf("no %q in\n%s", row, summary)
		}
	}
}

func TestOneDifferenceIsReportedReproducedAndExplained(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.sides(pathScript, changed(t, pathScript, `"3 tests passed"`, `"4 tests passed"`))
	code, summary, found := w.run("--mode", "manual-push")
	if code != 1 || len(found) != 1 {
		t.Fatalf("exit %d, %v", code, found)
	}
	got := found[0]
	if got.Check != "alpha" || got.Field != "detail" || got.Old[0] != "3 tests passed" || got.New[0] != "4 tests passed" {
		t.Errorf("%+v", got)
	}
	if !strings.Contains(summary, "| alpha | 0 / 0 / 1 / 0 |") || !strings.Contains(summary, "| beta | 1 / 0 / 0 / 0 |") {
		t.Error(summary)
	}

	if output, err := exec.Command("/bin/sh", "-c", got.Reproduce).CombinedOutput(); err == nil || err.(*exec.ExitError).ExitCode() != 1 {
		t.Fatalf("the reproduce command: %v: %s", err, output)
	}
	again := w.records("out/reproduce/differences.jsonl")
	if len(again) != 1 || compact(again[0].difference) != compact(got.difference) || again[0].Commit != got.Commit {
		t.Errorf("reproduced %+v", again)
	}

	entry := `[{"id": "count", "what": {"fields": ["detail"], "check": "alpha", "pattern": "^[34] tests", "with": "N tests"},
		"reason": "r", "task": "1", "approvedByOwner": APPROVED}]`
	w.write("waiting.json", strings.Replace(entry, "APPROVED", "null", 1), 0o600)
	code, summary, found = w.run("--mode", "manual-push", "--explained", w.path("waiting.json"))
	if code != 1 || len(found) != 1 || len(found[0].Waiting) != 1 || !strings.Contains(summary, "no: counted as unexplained") {
		t.Errorf("without the owner's date: exit %d, %+v", code, found)
	}
	w.write("approved.json", strings.Replace(entry, "APPROVED", `"2026-12-28"`, 1), 0o600)
	code, summary, found = w.run("--mode", "manual-push", "--explained", w.path("approved.json"))
	if code != 0 || len(found) != 0 || !strings.Contains(summary, "| alpha | 0 / 1 / 0 / 0 |") {
		t.Errorf("approved: exit %d, %+v\n%s", code, found, summary)
	}
}

// The script fails when it finds anything of the side before, and shows all it can see of its surroundings.
func TestBothSidesSeeTheSame(t *testing.T) {
	t.Setenv("CI_SCOPE_AGENT_TOKEN", "secret-of-this-device")
	w := newWorld(t)
	script := `
for left in "$HOME/left" "$TMPDIR/left" "$HOME/.cache/left" "$HOME/.ci-scope/left" left ../left ../../left ../../bin/left ../../home/left; do
  [ -e "$left" ] && { echo "found $left"; exit 1; }
done
mkdir -p "$HOME/.cache/locked/in" && chmod 500 "$HOME/.cache/locked"
touch "$HOME/left" "$TMPDIR/left" "$HOME/.cache/left" "$HOME/.ci-scope/left" left ../left ../../left ../../bin/left ../../home/left
rm "$(command -v ruff)" && chmod 500 ../../bin
seen=$( { env | grep -v '^_=' | sort; pwd; git status --porcelain; git log -1 --format=%H; ls "$HOME/.ci-scope/gates" ../../bin; } | tr '\n"\\' '   ')
echo "CI Scope: PASSED"
echo '{"results": [{"id": "alpha", "status": "passed", "detail": "'"$seen"'"}], "configVersion": 7}'
`
	w.sides(script, script)
	if code, summary, found := w.run(); code != 0 {
		t.Errorf("exit %d, %+v\n%s", code, found, summary)
	}
	w.sides(script, changed(t, script, `"detail": "`, `"detail": "new `)) // so the report shows what both saw
	_, _, found := w.run()
	if shown := w.read("out/differences.jsonl"); len(found) != 4 || !strings.Contains(shown, "TZ=UTC") || strings.Contains(shown, "secret-of-this-device") {
		t.Errorf("%+v", found)
	}
}

func TestAHookSeesTheChangeInTheIndex(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	script := `echo "$(git log -1 --format=%s) $(git diff --cached --name-only) $*" | sed "s|--root .*||"
echo '{"results": [{"id": "alpha", "status": "passed", "detail": ""}], "configVersion": 7}'`
	w.sides(pathScript, script)
	_, _, found := w.run()
	want := map[string]string{
		"hook-commit":  "a.txt tests/a_test.txt check --hook --tier commit --json",
		"hook-push":    "tests/a_test.txt  check --hook --tier push --json",
		"manual-push":  "tests/a_test.txt  check --tier push --json ",
		"pull_request": "tests/a_test.txt  check --event pull_request --tier push --json --base " + w.git("rev-parse", "origin/main") + " --head " + w.git("rev-parse", "HEAD") + " --repository acme/demo ",
	}
	for _, one := range found {
		if one.Field == fieldVerdict {
			if one.New[0] != want[one.Mode] {
				t.Errorf("%s: %q, not %q", one.Mode, one.New[0], want[one.Mode])
			}
			delete(want, one.Mode)
		}
	}
	if len(want) != 0 {
		t.Errorf("not seen: %v", want)
	}
}

func TestTheWorktreesGoWhateverTheRunDid(t *testing.T) {
	t.Parallel()
	crash := `mkdir locked && touch locked/file && chmod 500 locked; kill -9 $$`
	for name, scripts := range map[string][2]string{
		"old crashes":            {crash, pathScript},
		"new crashes":            {pathScript, crash},
		"a side breaks its .git": {pathScript, pathScript + "echo broken > .git; echo more"},
		"a side deletes it all":  {pathScript, pathScript + `rm -rf "$PWD"; echo more`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.git("worktree", "add", "-q", "--detach", w.path("mine"))
			if err := os.Rename(w.path("mine"), w.path("away")); err != nil { // on a disk that is not there now
				t.Fatal(err)
			}
			w.sides(scripts[0], scripts[1])
			before := w.state()
			if code, _, _ := w.run(); code != 1 {
				t.Errorf("exit %d", code)
			}
			if after := w.state(); after != before {
				t.Errorf("the clone was\n%s\nand is\n%s", before, after)
			}
		})
	}
}

func TestACrashIsADifference(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.sides(pathScript, "echo why >&2; kill -9 $$")
	_, _, found := w.run("--mode", "hook-push")
	if len(found) == 0 || found[0].Field != fieldExit || found[0].New[0] != "-9" || found[0].NewStderr != "why" {
		t.Errorf("%+v", found)
	}
}

func TestAStoppedToolLeavesNothing(t *testing.T) {
	w := newWorld(t)
	t.Setenv("TMPDIR", w.path("tmp"))
	if err := os.Mkdir(w.path("tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.sides(w.stubborn("hidden")+"touch "+w.path("started")+"; "+w.recorded("pids"), pathScript)
	before := w.state()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(w.path("started")); err == nil {
				stop()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if code, _ := w.start(ctx); code != 2 {
		t.Errorf("exit %d", code)
	}
	if after := w.state(); after != before {
		t.Errorf("the clone was\n%s\nand is\n%s", before, after)
	}
	if left, err := filepath.Glob(w.path("tmp/*")); err != nil || len(left) > 0 {
		t.Errorf("left: %v %v", left, err)
	}
	w.noneRuns("hidden", "pids")
}

func TestFourJobsGiveTheSameReport(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for number := 2; number < 6; number++ {
		w.pull(number, w.commit("b.txt", strings.Repeat("x", number)))
	}
	w.sides(pathScript, changed(t, pathScript, `"detail": ""`, `"detail": "'$(git log -1 --format=%h)" "$PWD'"`))
	args := []string{"--out", w.path("out")}
	_, summary, one := w.run(append(args, "--jobs", "1")...)
	differences := w.read("out/differences.jsonl")
	_, again, _ := w.run(append(args, "--jobs", "4")...)
	if len(one) != 20 || summary != again || differences != w.read("out/differences.jsonl") {
		t.Errorf("%d differences\n%s\n%s", len(one), summary, again)
	}
}

func TestARunWithoutAnyResultProvesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.sides("echo same", "echo same")
	code, summary, _ := w.run("--mode", "hook-push")
	if code != 1 || !strings.Contains(summary, "| (run) | 0 / 0 / 0 / 1 |") || !strings.Contains(summary, "neither side gave a result") {
		t.Errorf("exit %d\n%s", code, summary)
	}
	w.sides("sleep 600", pathScript) // the slow side first: no healthy one has to be fast enough
	code, summary, _ = w.run("--mode", "hook-push", "--timeout", "1s")
	if code != 1 || !strings.Contains(summary, "old side: sh ran longer than 1s") {
		t.Errorf("exit %d\n%s", code, summary)
	}
	w.write("history/demo.jsonl", "", 0o600)
	if code, stderr := w.start(t.Context()); code != 2 || !strings.Contains(stderr, "nothing was compared") {
		t.Errorf("exit %d, %s", code, stderr)
	}
}

func TestInjections(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.sides(pathScript, pathScript+"\ncargo test >/dev/null") // reached only when the tests pass
	if _, _, found := w.run("--mode", "hook-push"); len(found) != 1 || found[0].Field != fieldCalls {
		t.Errorf("%+v", found)
	}
	_, summary, _ := w.run("--mode", "hook-push", "--inject", "tests-fail")
	if !strings.Contains(summary, "Injected: `tests-fail`.") || !strings.Contains(summary, `exit 9 and 9`) {
		t.Error(summary)
	}
	if code, stderr := w.start(t.Context(), "--inject", "nothing-like-it"); code != 2 || !strings.Contains(stderr, "no --inject") {
		t.Errorf("exit %d, %s", code, stderr)
	}
}
