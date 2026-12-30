// What a run tells the gate, and what must not get past it.
package testprotection

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const unknownCommits = "test-protection: the commits to compare are not known"

func TestCommitsThatGitWouldReadAsSomethingElseAreAnError(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, nil)
	r.commit()
	out := filepath.Join(t.TempDir(), "out")
	for _, changes := range []gitfiles.Changes{
		{Committed: true, Base: "--output=" + out, Head: "HEAD"}, {Committed: true, Base: "base", Head: "-x"}, {Base: "-x"},
		{Committed: true, Base: "", Head: "HEAD"}, {Committed: true, Base: "base"},
	} {
		in := gate.Input{Root: r.root, Base: changes.Base, Head: changes.Head, Mode: gate.Worktree, Event: gate.PullRequest}
		if changes.Committed {
			in.Mode = gate.Committed
		}
		got := (Gate{}).Run(t.Context(), in)
		if got.Status != result.Failed || got.Detail != unknownCommits {
			t.Errorf("%+v: %+v", changes, got)
		}
	}
	if code, _, stderr := r.run("--git-mode", "committed", "--base=--output="+out); code != 2 || stderr != unknownCommits+"\n" {
		t.Errorf("exit %d, %q", code, stderr)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("git wrote a file")
	}
}

func TestAFailureAsksNobody(t *testing.T) {
	r := editedRepo(t, map[string]string{"tests/new.py": "a\n"})
	t.Setenv(reasonVariable, "why")
	// Both edits are found before git fails: it cannot read the file whose added lines it is asked for.
	r.write("tests/untracked.py", "")
	if err := os.Chmod(filepath.Join(r.root, "tests/untracked.py"), 0); err != nil {
		t.Fatal(err)
	}
	got := (Gate{}).Run(t.Context(), gate.Input{Root: r.root, Base: "HEAD", Mode: gate.Worktree, Event: gate.Local,
		OpenRequest: func(context.Context, []gate.TestEdit, string) (int64, error) {
			t.Error("the owner is asked")
			return 0, nil
		}})
	if got.Status != result.Failed || !got.Unstructured || got.Deferred || !strings.HasPrefix(got.Detail, "test-protection: open ") ||
		!strings.HasSuffix(got.Detail, "permission denied") {
		t.Errorf("%+v", got)
	}
}

func TestATestThatGitCannotReadIsAnErrorAndNoEmptyRequest(t *testing.T) {
	t.Parallel()
	// With two objects in .git/objects/17 git packs them all after a commit, and the removed one is back. Here only the id
	// of the commit varies, and no other starts with 17.
	r := newRepo(t, map[string]string{"tests/b.py": "a\n"})
	r.remove("tests/b.py")
	const id = "78981922613b2afb6025042ff6bd878ac1994e85" // of "a\n"
	r.remove(".git/objects/" + id[:2] + "/" + id[2:])
	if findings, items, err := r.worktree().Run(t.Context()); err == nil || !strings.Contains(err.Error(), id) {
		t.Errorf("%+v, %+v, %v", findings, items, err)
	}
}

func TestOnlyALocalRunAsksTheOwner(t *testing.T) {
	r := editedRepo(t, nil)
	t.Setenv(reasonVariable, "\u00a0why \n")
	for event, want := range map[string]string{
		gate.Local:       " | could not ask the owner: no",
		gate.PullRequest: "",
	} {
		asked := 0
		got := (Gate{}).Run(t.Context(), gate.Input{Root: r.root, Base: "HEAD", Mode: gate.Worktree, Event: event,
			OpenRequest: func(_ context.Context, edits []gate.TestEdit, reason string) (int64, error) {
				asked++
				if len(edits) != 1 || edits[0].Path != daemon || reason != "why" {
					t.Errorf("asks for %+v because %q", edits, reason)
				}
				return 0, errors.New("no")
			}})
		if finding := daemon + " test-modified: existing test file has removed or changed lines"; got.Detail != finding+want {
			t.Errorf("%s: %q", event, got.Detail)
		}
		if (asked == 1) != (event == gate.Local) {
			t.Errorf("%s: asked %d times", event, asked)
		}
	}
}

// A hook of `git commit <file>` gets an index of its own; the gate looks at the project's, as when it was a command.
func TestTheVariablesOfAHookAreNotUsed(t *testing.T) {
	r := editedRepo(t, map[string]string{"Makefile": "a:\n"})
	r.write("Makefile", "b:\n")
	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "none"))
	t.Setenv("GIT_DIR", filepath.Join(r.root, "nowhere"))
	r.wantRules(r.worktree(), daemon+" test-modified", "Makefile runner-config-changed")
}

func TestTheCopyOfTheWorkingTreeIsRemovedAndNeeded(t *testing.T) {
	r := editedRepo(t, nil)
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	r.wantRules(r.worktree(), daemon+" test-modified")
	if left, err := os.ReadDir(temporary); err != nil || len(left) != 0 {
		t.Errorf("left %v, %v", left, err)
	}
	moved := newRepo(t, map[string]string{"tests/a.rs": "#[test]\nfn a() {}\n"})
	moved.remove("tests/a.rs")
	shorter := newRepo(t, map[string]string{"tests/a.py": "a\nb\n"})
	shorter.write("tests/a.py", "a\n")
	staged := newRepo(t, map[string]string{"a": ""})
	staged.write("tests/a.py", "a\n")
	staged.git("add", "-A")
	runner := newRepo(t, map[string]string{"Makefile": "a:\n"})
	runner.write("Makefile", "b:\n")
	cargo := newRepo(t, map[string]string{"Cargo.toml": "autotests = true\n"})
	cargo.write("Cargo.toml", "autotests = false\n")
	t.Setenv("TMPDIR", filepath.Join(temporary, "missing"))
	for _, scan := range []Scan{r.worktree(), moved.worktree(), shorter.worktree(), staged.worktree(), runner.worktree(), cargo.worktree()} {
		if findings, _, err := scan.Run(t.Context()); err == nil {
			t.Errorf("%s: no error without a place for it: %+v", scan.Root, findings)
		}
	}
}

// Python read a "\r" as the end of a line, git does not: the reason would stand on another line than the marker.
func TestAnAllowSkipOnAnotherLineOfTheSameGitLineAllowsNothing(t *testing.T) {
	t.Parallel()
	const marker = "it.skip('a', f);" // allow-skip: rule fixture
	r := newRepo(t, map[string]string{"a": "", "tests/b.js": "it(() => {\n  f();\n});\n"})
	r.write("tests/a.test.js", marker+"\r// allow-skip: x\n// allow-skip: x\u2028"+marker+marker+"\u2029"+marker+"\n\n"+marker+" // allow-skip: x\n")
	r.write("tests/b.js", "it(() => {\n  a();\r  return;\n  f();\n});\n")
	want := []string{"tests/a.test.js:1 test-skip-added", "tests/a.test.js:2 test-skip-added", "tests/b.js:2 test-early-exit-added"}
	r.wantRules(r.worktree(), want...)
	r.wantRules(r.committed(), want...)
}

func TestAFileNameThatEndsWithALineBreakIsProtected(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"a_test.go\n": "a\n", "Makefile\n": "a\n"})
	r.write("a_test.go\n", "b\n")
	r.write("Makefile\n", "b\n")
	r.wantRules(r.worktree(), "a_test.go\n test-modified", "Makefile\n runner-config-changed")
	pattern, err := compilePython(`^spec$|[$]$`)
	if err != nil || !pattern.MatchString("spec\n") || !pattern.MatchString("a$") || pattern.MatchString("specs") || pattern.MatchString("a\n") {
		t.Errorf("%s, %v", pattern, err)
	}
}

// The runner reports a crash of the check, but only one it sees: in a goroutine of its own it would end the process.
func TestACrashOfEitherHalfIsOneOfTheCaller(t *testing.T) {
	t.Parallel()
	crash := func() { panic("crash") }
	for name, halves := range map[string][2]func(){"aside": {crash, func() {}}, "here": {func() {}, crash}} {
		func() {
			defer func() {
				if got := recover(); got != "crash" {
					t.Errorf("%s: %v", name, got)
				}
			}()
			together(halves[0], halves[1])
			t.Errorf("%s: no crash", name)
		}()
	}
}

func TestACrashWaitsForTheOtherHalf(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"a": ""})
	crashing, ended := make(chan struct{}), false
	func() {
		defer func() { _ = recover() }()
		together(func() {
			<-crashing
			r.git("status") // far longer than a panic takes to arrive
			ended = true
		}, func() {
			close(crashing)
			panic("crash")
		})
	}()
	if !ended {
		t.Error("the other half still runs")
	}
}

// The branch added a test and it is deleted now: the comparison with the base sees no change at all, so with the failure
// of the other one lost the check would pass.
func TestAFailureOfTheComparisonWithHeadIsAnError(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"a": ""})
	r.write("tests/a.py", "b\n")
	r.commit()
	r.remove("tests/a.py")
	const id = "61780798228d17af2d34fce4cfbdf35556832472" // of "b\n"
	r.remove(".git/objects/" + id[:2] + "/" + id[2:])
	scan := Scan{Root: r.root, Changes: gitfiles.Changes{Base: "base"}}
	if findings, _, err := scan.look(t.Context()); err != nil || len(findings) != 0 {
		t.Errorf("the base alone: %+v, %v", findings, err)
	}
	if findings, _, err := scan.Run(t.Context()); err == nil || !strings.Contains(err.Error(), id) {
		t.Errorf("%+v, %v", findings, err)
	}
}

func TestAWrongFlagAndNoProjectAreErrors(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"locked": "{}", "broken": "{"})
	if err := os.Chmod(filepath.Join(r.root, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	for want, args := range map[string][]string{
		"unexpected end of JSON input":          {"--root", r.root, "--config", filepath.Join(r.root, "broken")},
		"permission denied":                     {"--root", r.root, "--config", filepath.Join(r.root, "locked")},
		`--mode is new or all, not "x"`:         {"--root", t.TempDir(), "--mode", "x"},
		"not defined: -nope":                    {"--root", t.TempDir(), "--nope"},
		"test-protection: --root is required\n": {"--base", "HEAD"}, // without it git would take the current folder
	} {
		var stdout, stderr strings.Builder
		if code := Main(t.Context(), args, &stdout, &stderr); code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), want) {
			t.Errorf("%q: exit %d, %q, %q", args, code, stdout.String(), stderr.String())
		}
	}
}

// Python looked at the end of the output only: with enough runner files after it, the edit of a test did not count.
func TestAnEditOfATestStopsTheCommitHoweverMuchFollows(t *testing.T) {
	files := map[string]string{"tests/a.py": "a\n"}
	for at := range 60 {
		files[fmt.Sprintf("zz/%s/%d/Makefile", strings.Repeat("d", 200), at)] = "a:\n"
	}
	r := newRepo(t, files)
	for path := range files {
		r.write(path, "b\n")
	}
	t.Setenv(reasonVariable, "")
	in := gate.Input{Root: r.root, Base: "base", Mode: gate.Worktree, Event: gate.Local}
	for _, state := range []string{"on disk", "the runner files are committed"} {
		got := (Gate{}).Run(t.Context(), in)
		if got.Deferred || !strings.Contains(got.Detail, "tests/a.py test-modified") || !strings.Contains(got.Detail, "(+60 more)") {
			t.Errorf("%s: %+v", state, got)
		}
		r.git("add", "zz")
		r.git("commit", "-q", "--allow-empty", "-m", "c")
	}
}
