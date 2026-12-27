// Tests which shell commands count as a push and which directory each acted on.
package hook

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"
)

// pushCases: each command, run from /work with HOME=/home/me, and the directories of its pushes.
var pushCases = []struct {
	command string
	want    []string
}{
	{"git push", []string{"/work"}},
	{"git push -u origin feat/x --force-with-lease", []string{"/work"}},
	{"git add . && git commit -m 'git push' && git push", []string{"/work"}},
	{"make; git push origin HEAD", []string{"/work"}},
	{"git -C /repos/a push", []string{"/repos/a"}},
	{"git -C sub push", []string{"/work/sub"}},
	{`git -C "CI Scope Swift" push`, []string{"/work/CI Scope Swift"}},
	{`cd "/repos/CI Scope Swift" && git push`, []string{"/repos/CI Scope Swift"}},
	{"cd /repos/b && git push && gh pr create --fill", []string{"/repos/b", "/repos/b"}},
	{"gh pr ready", []string{"/work"}},
	{"gh pr ready 12", []string{}},
	{"GIT_SSH_COMMAND=ssh git push", []string{"/work"}},
	{"git -c core.x=1 --no-pager push", []string{"/work"}},
	{"(cd /repos/c && git push)", []string{"/repos/c"}},
	{"cd ~/r && git push", []string{"/home/me/r"}},
	{"git push --dry-run", []string{}},
	{"git push -n origin", []string{}},
	{"echo git push", []string{}},
	{"git pushx", []string{}},
	{`echo "git push && gh pr create"`, []string{}},
	{"'git push'", []string{}},
	{"git status && git log", []string{}},
	{"gh pr view 3", []string{}},
	{"cat <<EOF\ngit push\nEOF\necho done", []string{}},
	{"cat <<'EOF' > f\ngit push\n  EOF\ngit push", []string{}},
	{"cat <<'EOF' > f\ngit push\nEOF\ngit push", []string{"/work"}},
	{"cat <<-EOF\n\tgit push\n\tEOF\ngit push", []string{"/work"}},
	{"git commit -m \"$(cat <<'EOF'\nsay 5\" wide\nEOF\n)\" && git push", []string{"/work"}},
	{"echo \"$(git -C /x push)\"", []string{"/x"}},
	{"{ git push; }", []string{"/work"}},
	{"if true; then make; else git push; fi", []string{"/work"}},
	{"! git push", []string{"/work"}},
	{"time git push", []string{"/work"}},
	{"/usr/bin/git push", []string{"/work"}},
	{"gh -R o/r pr create", []string{}},
	{"pushd /a && make && popd && git push", []string{"/work"}},
	{"cd -P /a && git push", []string{"/a"}},
	{"git --git-dir /r/.git push", []string{"/r"}},
	{"git --work-tree=/w push", []string{"/w"}},
	{"git --git-dir=.git push", []string{"/work"}},
	{"git push origin -o x :old", []string{}},
	{"git commit -m x # git push", []string{}},
	{"cd $REPO && git push", []string{""}},
	{"git -C \"$R\" push", []string{""}},
	{"(cd /a && make); git push", []string{"/work"}},
	{"(cd /a && git push) && git -C ci-gates push", []string{"/a", "/work/ci-gates"}},
	{"sudo git push", []string{"/work"}},
	{"env FOO=1 git push", []string{"/work"}},
	{"timeout 60 git push", []string{"/work"}},
	{"git push origin --delete old", []string{}},
	{"git push -d origin old", []string{}},
	{"git push origin :old", []string{}},
	{"git push --tags", []string{}},
	{"git push origin :old feat", []string{"/work"}},
	{"git push -o ci.skip origin feat", []string{"/work"}},
	{"grep -q foo <<< bar\ngit push", []string{"/work"}},
	{"cat <<<\"x\"\ngit push", []string{"/work"}},
	{"git push --tags origin feat", []string{"/work"}},
	{"git push origin HEAD --tags", []string{"/work"}},
	{"timeout -s KILL 60 git push", []string{"/work"}},
	{"sudo -u bob git push", []string{"/work"}},
	{"nice git push", []string{"/work"}},
	{"nice -n 5 git -C /n push", []string{"/n"}},
	{"env -C /e git push && git push", []string{"/e", "/work"}},
	{"gh --repo=o/n pr create", []string{}},
	{"gh pr create --dry-run", []string{}},
	{"git push origin :old 2>&1", []string{}},
	{"git push origin :old >/dev/null", []string{}},
	{"git push origin :old > out.log", []string{}},
	{"git push>log", []string{"/work"}},
	{"git push &> log", []string{"/work"}},
	{"git push 2>&1 | tee log", []string{"/work"}},
	{"x=`git -C /b push`", []string{"/b"}},
	{"echo \"`git push`\"", []string{"/work"}},
	{"echo `cd /q && make`; git push", []string{"/work"}},
	{"((x<<2))\ngit push", []string{"/work"}},
	{"(( n = n<<1 ))\ngit -C /r push", []string{"/r"}},
	{"echo $((1<<3)) && git push", []string{"/work"}},
}

func TestPushDirectoriesMatching(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for _, tc := range pushCases {
		got, _ := pushDirectories(tc.command, "/work")
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: got %q, want %q", tc.command, got, tc.want)
		}
	}
}

func TestPushDirectoriesWithoutCwd(t *testing.T) {
	if got, _ := pushDirectories("git push", ""); !reflect.DeepEqual(got, []string{""}) {
		t.Fatalf("relative push without cwd must be unknown, got %q", got)
	}
	if got, _ := pushDirectories("git -C /abs push", ""); !reflect.DeepEqual(got, []string{"/abs"}) {
		t.Fatalf("got %q", got)
	}
}

func TestParseHookInputCommandShapes(t *testing.T) {
	in, ok := parseHookInput([]byte(`{"session_id":"s","cwd":"/w","tool_name":"Bash","tool_input":{"command":"git push"},"stop_hook_active":true}`))
	if !ok || in.command != "git push" || in.sessionID != "s" || in.cwd != "/w" {
		t.Fatalf("%+v", in)
	}
	in, _ = parseHookInput([]byte(`{"tool_input":{"command":["bash","-lc","git push"]}}`))
	if in.command != "git push" {
		t.Fatalf("argv form: %q", in.command)
	}
	if _, ok := parseHookInput([]byte(`not json`)); ok {
		t.Fatal("malformed input accepted")
	}
}

func TestMatchingPushRefspec(t *testing.T) {
	for command, want := range map[string][]string{
		"git push origin :":    {"/work"},
		"git push origin :old": {},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestAssignmentWithUnknownValueStillPrefixesPush(t *testing.T) {
	for command, want := range map[string][]string{
		`GIT_SSH_COMMAND="ssh -i $HOME/.ssh/k" git push`: {"/work"},
		"GH_TOKEN=$(cat tok) gh pr create --fill":        {"/work"},
		"env GH_TOKEN=$T gh pr create --fill":            {"/work"},
		"$GIT push":                                      {},
		`git -C "$R" push`:                               {""},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestPullRequestCommandsNamingAnotherPullRequest(t *testing.T) {
	for command, want := range map[string][]string{
		"gh pr ready --undo":                               {},
		"gh pr ready https://github.com/o/r/pull/5":        {},
		"gh pr create --head other --fill":                 {},
		"gh pr create -H other --fill":                     {},
		"gh pr create --head=other":                        {},
		`gh pr create --title "Fix it" --body "x" --draft`: {"/work"},
		"git push -onodeploy origin feat":                  {"/work"},
		"git push -fonodeploy origin feat":                 {"/work"},
		"git push -o nodeploy origin feat":                 {"/work"},
		"git push -no x origin":                            {},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestTagOnlyPushIsNotACommitPush(t *testing.T) {
	for command, want := range map[string][]string{
		"git push origin tag v1":                       {},
		"git push origin refs/tags/v1":                 {},
		"git push origin +refs/tags/v1":                {},
		"git push origin HEAD:refs/tags/v1":            {},
		"git push origin tag v1 feat":                  {"/work"},
		"git push origin refs/tags/v1 HEAD":            {"/work"},
		"git push origin feat":                         {"/work"},
		"git push origin +feat":                        {"/work"},
		"git push origin :old":                         {},
		"git push origin refs/tags/v1:refs/heads/main": {"/work"},
		"git push origin refs/tags/v1:main":            {"/work"}, // a branch main on the remote takes it
		"git push origin +tag v1":                      {"/work"},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestDeeplyNestedSubstitutionIsBounded(t *testing.T) {
	for _, prefix := range []string{"$(", `"$(`} {
		command := strings.Repeat(prefix, 1<<18) + "git push"
		started := cpuTime(t)
		got, _ := pushDirectories(command, "/work")
		if used := cpuTime(t) - started; used > 3*time.Second {
			t.Fatalf("%q nesting used %s of CPU (%v)", prefix, used, got)
		}
	}
	var out bytes.Buffer
	if code := RunHook([]string{"pushed"}, strings.NewReader(`{"session_id":"s","tool_input":{"command":"`+strings.Repeat("$(", 1<<20)+`"}}`), &out, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestLongCdChainStaysFast(t *testing.T) {
	got, _ := pushDirectories(strings.Repeat("cd a/b/c && ", 1<<10)+"git push", "/work")
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("got %q", got)
	}
	assertLinear(t, "cd a/b/c && true") // a CPU time ratio, not a fixed bound: holds on a loaded machine under -race
}

func TestLexerSubshellsAndProcessSubstitution(t *testing.T) {
	for command, want := range map[string][]string{
		"((cd /r && git push) || true)":               {"/r"},
		"diff <(git push) x":                          {"/work"},
		"cat >(git push)":                             {"/work"},
		"(( n = 1 )) && git push":                     {"/work"},
		"((cd /r && git push) ; (cd /s && git push))": {"/r", "/s"},
		"gh pr create -R o/r":                         {},
		"gh pr ready 3 --repo o/r":                    {},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestWrapperChdirOptions(t *testing.T) {
	for command, want := range map[string][]string{
		"env --chdir=/repo git push":       {"/repo"},
		"env --chdir /repo git push":       {"/repo"},
		"env -C /repo git push":            {"/repo"},
		"sudo -D /repo git push":           {"/repo"},
		"sudo --chdir=/repo git push":      {"/repo"},
		"env --unset X git push":           {"/work"},
		"env --chdir=/repo true; git push": {"/work"},
	} {
		if got, _ := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

func TestUnclosedArithmeticStaysLinear(t *testing.T) {
	for _, unit := range []string{"((", "$( ((x) ) )\n", `"$(((x)))"`} {
		assertLinear(t, unit)
	}
}

// assertLinear: sixteen times the input takes about sixteen times the CPU time, not 256.
func assertLinear(t *testing.T, unit string) {
	t.Helper()
	timed := func(n int) time.Duration {
		command := strings.Repeat(unit, n) + " && git push"
		best := time.Hour
		for range 3 {
			started := cpuTime(t)
			pushDirectories(command, "/work")
			best = min(best, cpuTime(t)-started)
		}
		return best
	}
	// Sixteen times the input: about 16x the time when linear, 256x when quadratic. The limit sits 4x from both, so slower
	// cores or garbage collection do not fail it (at load 229 the CPU ratio reached 34, the wall clock's 328).
	n := (1 << 16) / len(unit)
	small, large := timed(n), timed(16*n)
	if large > 64*small {
		t.Fatalf("%q not linear: %s for 16x the input of %s", unit, large, small)
	}
}

func TestAnsiQuotesAndCasePatterns(t *testing.T) {
	for command, want := range map[string][]string{
		`echo $'don\'t' && git push`:                           {"/work"},
		`echo $'a\\' && git push`:                              {"/work"},
		"(cd /r2; case x in a) git push;; esac)":               {"/r2"},
		"case $x in\n(a|b) cd /r3 && git push ;;\n*) ;;\nesac": {"/r3"},
		"case x in a) true;; b) git -C /r4 push;& esac":        {"/r4"},
		"x=$(case y in a) echo;; esac); git push":              {"/work"},
		"(cd /r5); git push":                                   {"/work"},
		"(cd /r6; case x in a) true;; b) git push;; esac)":     {"/r6"},
		"(cd /r9; case x in (a) git push;; esac)":              {"/r9"},
		"(cd /r10; case x in a) true;;& b) git push;; esac)":   {"/r10"},
	} {
		if got, background := pushDirectories(command, "/work"); !reflect.DeepEqual(got, want) || background {
			t.Errorf("%q: got %q background=%v, want %q", command, got, background, want)
		}
	}
}
