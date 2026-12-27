// The installed git hook script (scripts/hooks/ci-scope-hook), driven by real git pushes to a temporary remote.
package upgrade

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The check refuses the push tier only, as the rule "version must be greater than main" of project-tests does when
// HEAD is main. Both stubs record what they were given.
const (
	checkStub   = "#!/bin/sh\necho \"$*\" >\"$OUT/call\"\ncase \"$*\" in *'--tier push'*) exit 1 ;; esac\n"
	projectStub = "#!/bin/sh\necho \"$1\" >\"$OUT/remote\"\ncat >\"$OUT/refs\"\n[ ! -e \"$OUT/refuse\" ]\n"
)

// hookRepo is a repository whose HEAD is the remote's main, with the hook script installed.
type hookRepo struct {
	t   *testing.T
	out string // the folder of the stubs and their records; the repository is out/repo
}

func newHookRepo(t *testing.T) hookRepo {
	t.Helper()
	for _, entry := range os.Environ() { // a calling hook's GIT_DIR or the agent's config must not reach this git
		if name, value, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, value) // restored after the test
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	r := hookRepo{t, t.TempDir()}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t",
		"CI_SCOPE_CLI": filepath.Join(r.out, "check"), "OUT": r.out} {
		t.Setenv(name, value)
	}
	r.git("init", "-q", "--bare", "../remote.git")
	r.git("init", "-q", "-b", "main")
	r.git("commit", "-q", "--allow-empty", "-m", "one")
	r.git("remote", "add", "origin", "../remote.git")
	r.git("push", "-q", "origin", "main", "main:old", "main:refs/tags/v0")
	r.git("tag", "-a", "v1", "-m", "v1")
	r.git("tag", "v2")
	hook, err := os.ReadFile("../../../../scripts/hooks/ci-scope-hook")
	if err != nil {
		t.Fatal(err)
	}
	r.write("hooks/pre-push", string(hook))
	r.write("check", checkStub)
	r.write("repo/.git/hooks/pre-push", projectStub)
	r.git("config", "core.hooksPath", filepath.Join(r.out, "hooks"))
	return r
}

func (r hookRepo) write(name, text string) {
	r.t.Helper()
	path := filepath.Join(r.out, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		r.t.Fatal(err)
	}
}

func (r hookRepo) command(args ...string) *exec.Cmd {
	command := exec.CommandContext(r.t.Context(), "git", args...)
	command.Dir = filepath.Join(r.out, "repo")
	if err := os.MkdirAll(command.Dir, 0o755); err != nil {
		r.t.Fatal(err)
	}
	return command
}

func (r hookRepo) git(args ...string) string {
	r.t.Helper()
	output, err := r.command(args...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// recorded is what a stub wrote, "" when it did not run.
func (r hookRepo) recorded(name string) string {
	data, err := os.ReadFile(filepath.Join(r.out, name))
	if err != nil && !os.IsNotExist(err) {
		r.t.Fatal(err)
	}
	return string(data)
}

func TestAPushOfTagsOnlyRunsTheFastChecksOnly(t *testing.T) {
	r := newHookRepo(t) // one for all cases: a dry run calls the hook and changes nothing
	for name, test := range map[string]struct {
		refs []string
		tier string
	}{
		"annotated tag":                {[]string{"v1"}, "commit"},
		"several tags":                 {[]string{"v1", "v2"}, "commit"},
		"all tags":                     {[]string{"--tags"}, "commit"},
		"deleted tag":                  {[]string{":refs/tags/v0"}, "commit"},
		"branch":                       {[]string{"HEAD:refs/heads/new"}, "push"},
		"branch and tag":               {[]string{"HEAD:refs/heads/new", "v1"}, "push"},
		"tag and branch":               {[]string{"v1", "HEAD:refs/heads/zz"}, "push"},
		"tag pushed to a branch":       {[]string{"v2:refs/heads/new"}, "push"},
		"branch named like a tag":      {[]string{"HEAD:refs/heads/refs/tags/v1"}, "push"},
		"deleted branch":               {[]string{":old"}, "push"},
		"commit found by its message":  {[]string{":/one:refs/heads/new"}, "push"},
		"message that names a tag ref": {[]string{"HEAD^{/one| a refs/tags/x }:refs/heads/new"}, "push"},
	} {
		t.Run(name, func(t *testing.T) {
			output, err := r.command(append([]string{"push", "--dry-run", "origin"}, test.refs...)...).CombinedOutput()
			if accepted := err == nil; accepted != (test.tier == "commit") {
				t.Errorf("accepted = %v\n%s", accepted, output)
			}
			if got, want := r.recorded("call"), "--hook --tier "+test.tier+"\n"; got != want {
				t.Errorf("the check was called with %q, want %q", got, want)
			}
		})
	}
}

func TestTheProjectsPrePushHookGetsGitsRefsUnchanged(t *testing.T) {
	r := newHookRepo(t)
	r.write("check", "#!/bin/sh\ncat >/dev/null\n") // a check that reads its input must not take the refs
	head, tag, none := r.git("rev-parse", "HEAD"), r.git("rev-parse", "v1"), strings.Repeat("0", 40)
	r.git("push", "-q", "origin", "main:refs/heads/ветка", "v1")
	want := "refs/heads/main " + head + " refs/heads/ветка " + none + "\nrefs/tags/v1 " + tag + " refs/tags/v1 " + none + "\n"
	if got := r.recorded("refs"); got != want {
		t.Errorf("refs = %q, want %q", got, want)
	}
	if got := r.recorded("remote"); got != "origin\n" {
		t.Errorf("remote = %q", got)
	}
	r.git("push", "-q", "origin", "main") // nothing to push: git runs the hook with no line
	if got := r.recorded("refs"); got != "" {
		t.Errorf("refs = %q, want none", got)
	}
	r.write("refuse", "")
	if output, err := r.command("push", "origin", "v2").CombinedOutput(); err == nil {
		t.Errorf("the project's hook refused the push, but it was accepted\n%s", output)
	}
}
