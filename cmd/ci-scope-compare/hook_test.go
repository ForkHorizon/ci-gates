// What the sides get from git, and that the tool notices when they pass it on in different ways.
package main

import (
	"strings"
	"testing"
)

func TestGitStartsTheHookModes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	show := `seen="index=$GIT_INDEX_FILE dir=$GIT_DIR prefix=${GIT_PREFIX-none} author=$GIT_AUTHOR_DATE"` + "\n"
	w.sides(show+result, show+changed(t, result, `"detail": "`, `"detail": "new `))
	want := map[string]string{ // as `git commit` in a repository, `git push` in a worktree of one, and no git
		"hook-commit":  "index=.git/index dir= prefix= author=@946684800 +0000",
		"hook-push":    "index= dir=<work>/tree/.repository/.git/worktrees/demo prefix= author=",
		"manual-push":  "index= dir= prefix=none author=",
		"pull_request": "index= dir= prefix=none author=",
	}
	_, _, found := w.run()
	for _, one := range found {
		if one.Old[0] != want[one.Mode] || one.New[0] != "new "+want[one.Mode] {
			t.Errorf("%s: %q and %q", one.Mode, one.Old[0], one.New[0])
		}
	}
	if len(found) != len(want) {
		t.Errorf("%+v", found)
	}
}

func TestASideThatKeepsTheVariablesOfTheHookIsReported(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.sides("unset GIT_INDEX_FILE GIT_DIR GIT_PREFIX\n"+pathScript, pathScript)
	_, _, found := w.run()
	modes := map[string]string{}
	for _, one := range found {
		modes[one.Mode] += one.Field + strings.Join(one.New, " ")
	}
	if len(modes) != 2 || !strings.Contains(modes["hook-commit"], `"GIT_INDEX_FILE":".git/index"`) || !strings.Contains(modes["hook-push"], `"GIT_DIR":"<work>/tree/`) {
		t.Errorf("%+v", modes)
	}
}

// Else the commit would be there for whatever the side left running, and a push would reach a remote.
func TestTheCommitAndThePushNeverHappen(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m, err := newMachine(options{oldGates: w.path("old"), newBin: w.path("new")}, stubRules{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = removeAll(m.work) }()
	place, err := m.slot(0)
	if err != nil {
		t.Fatal(err)
	}
	head, base := w.git("rev-parse", "HEAD"), w.git("rev-parse", "origin/main")
	for _, how := range modes[:2] {
		if err := place.clear(); err != nil {
			t.Fatal(err)
		}
		folder := place.folder + "/tree/demo"
		u := unit{repo: &repository{name: "demo", slug: "a/b", clone: &clone{path: w.path("clones/demo")}}, head: head, base: base, mode: how}
		if err := u.repo.clone.checkout(t.Context(), folder, u); err != nil {
			t.Fatal(err)
		}
		before, err := git(t.Context(), folder, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		command, err := place.hook(t.Context(), folder, how, []string{"/usr/bin/true"})
		if err != nil {
			t.Fatal(err)
		}
		m.o.timeout = 1 << 40
		left, err := place.start(t.Context(), folder, command, place.environment(how, ""))
		if err != nil || left.exit != 1 {
			t.Errorf("%s: %v %+v", how.name, err, left)
		}
		if err := place.ofHook(&left); err != nil || left.exit != 0 {
			t.Errorf("%s: %v %+v", how.name, err, left)
		}
		if after, err := git(t.Context(), folder, "rev-parse", "HEAD"); err != nil || after != before {
			t.Errorf("%s: %v: HEAD was %s and is %s", how.name, err, before, after)
		}
		if how.hook == "pre-push" {
			if refs, err := git(t.Context(), place.folder+"/remote.git", "for-each-ref"); err != nil || refs != "" {
				t.Errorf("%v: pushed %s", err, refs)
			}
		}
	}
}

func TestTheCallsOfTheGatesAreCompared(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write("old/scripts/lines.py", "echo checked\n", 0o600)
	gates := `python3 "$HOME/.ci-scope/gates/scripts/lines.py" --max 600 | grep -q checked || exit 9` + "\n"
	w.sides(gates+pathScript, gates+pathScript)
	if code, summary, found := w.run("--mode", "manual-push"); code != 0 {
		t.Fatalf("exit %d %+v\n%s", code, found, summary)
	}
	w.sides(gates+pathScript, changed(t, gates, "600", "9999999")+pathScript)
	_, _, found := w.run("--mode", "manual-push")
	if len(found) != 1 || found[0].Field != fieldCalls || !strings.Contains(found[0].Old[0], `["<gates>/scripts/lines.py","--max","600"]`) || !strings.Contains(found[0].New[0], "9999999") {
		t.Errorf("%+v", found)
	}
}

func TestWhoGetsTheTokenIsCompared(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.sides("unset CI_SCOPE_CONFIG_TOKEN\n"+changed(t, pathScript, "[ -n \"$CI_SCOPE_TEST_EDIT_REASON\" ]", "false"), changed(t, pathScript, "[ -n \"$CI_SCOPE_TEST_EDIT_REASON\" ]", "false"))
	_, _, found := w.run("--mode", "manual-push")
	if len(found) == 0 || found[0].Field != fieldCalls || strings.Contains(strings.Join(found[0].Old, ""), "CI_SCOPE_CONFIG_TOKEN") ||
		!strings.Contains(strings.Join(found[0].New, ""), `"CI_SCOPE_CONFIG_TOKEN":"`+fakeToken+`","CI_SCOPE_URL":"<server>"`) {
		t.Errorf("%+v", found)
	}
}

func TestASideThatChangesTheGatesIsAnError(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	change := `echo more >> "$HOME/.ci-scope/gates/` + oldProgram + "\"\n"
	w.sides(pathScript, change+pathScript)
	code, summary, _ := w.run() // the next old side runs the program again, unchanged
	if code != 1 || strings.Count(summary, "new side: new changed the gates copy") != len(modes) || strings.Contains(summary, "old side:") {
		t.Errorf("exit %d\n%s", code, summary)
	}
}

func TestAnInjectedRuleThatNothingReachedIsNoTest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	quiet := "seen=x\n" + result
	w.sides(quiet, quiet)
	code, stderr := w.start(t.Context(), "--mode", "manual-push", "--inject", "tests-fail")
	summary := w.read("out/summary.md")
	if code != 2 || !strings.Contains(stderr, "no run reached the injected rule") || !strings.Contains(summary, "\n0 runs compared, 0 unexplained differences, 0 errors; runs that reached the injected rule: demo 0 of 1; the others do not count as compared.") ||
		!strings.Contains(summary, "## Runs that did not reach the injected rule\n\n- demo #1 ") {
		t.Errorf("exit %d, %s\n%s", code, stderr, summary)
	}
	once := `[ "$CI_SCOPE_ACTIVITY" = 1 ] && cargo test >/dev/null` + "\n" + quiet
	w.sides(once, once)
	code, summary, _ = w.run("--mode", "manual-push", "--mode", "pull_request", "--inject", "tests-fail")
	if code != 0 || !strings.Contains(summary, "\n1 runs compared, 0 unexplained differences, 0 errors; runs that reached the injected rule: demo 1 of 2;") || !strings.Contains(summary, "| alpha | – | 1 / 0 / 0 / 0 |") && !strings.Contains(summary, "| alpha | 1 / 0 / 0 / 0 |") {
		t.Errorf("exit %d\n%s", code, summary)
	}
	once = changed(t, once, "cargo test >/dev/null", "exec cargo test")
	w.sides(once, once)
	code, summary, _ = w.run("--mode", "pull_request", "--inject", "tests-hang", "--timeout", "15s")
	if code != 1 || !strings.Contains(summary, "ran longer than 15s") || !strings.Contains(summary, "the injected rule: demo 1 of 1;") {
		t.Errorf("a side that hangs: exit %d\n%s", code, summary)
	}
	w.sides(quiet, "seen=y\n"+result)
	code, _ = w.start(t.Context(), "--mode", "manual-push", "--inject", "tests-fail")
	summary = w.read("out/summary.md")
	if code != 2 || !strings.Contains(summary, "\n0 runs compared, 1 unexplained differences, 0 errors;") || len(w.records("out/differences.jsonl")) != 1 {
		t.Errorf("another difference: exit %d\n%s", code, summary)
	}
}
