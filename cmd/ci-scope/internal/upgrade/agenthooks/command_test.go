// The installed hook commands, run as the clients run them: through a shell with a minimal PATH.
package agenthooks

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// run fails the test when the command fails. The environment is exactly env.
func run(t *testing.T, env []string, stdin string, argv ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdin = "/", env, strings.NewReader(stdin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%q: %v\n%s", argv, err, out)
	}
}

func TestEveryInstalledCommandRunsWithAMinimalPath(t *testing.T) {
	t.Parallel()
	h := newHome(t, nil)
	cli := filepath.Join(h.path, ".config/ci-scope/hooks/ci-scope")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "../../..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	h.install()
	var commands []string
	for _, name := range []string{".claude/settings.json", ".codex/hooks.json"} {
		for _, event := range managed {
			commands = append(commands, h.commands(name, event)...)
		}
	}
	slices.Sort(commands)
	commands = slices.Compact(commands)
	if len(commands) != 4 { // PostToolUse and PostToolUseFailure share one
		t.Fatalf("the commands are %q", commands)
	}
	env := []string{"HOME=" + h.path, "PATH=/usr/bin:/bin", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	for _, command := range commands {
		if words, ok := splitWords(command); !ok || words[0] != cli {
			t.Errorf("%s does not start with %s", command, cli)
		}
		run(t, env, `{"session_id": "s1", "cwd": "/", "tool_name": "Bash", "tool_input": {"command": "ls"}}`, "/bin/sh", "-c", command)
	}
	// a real push: the hook must find git with the minimal PATH and record the repository
	repo := filepath.Join(h.path, "repo")
	run(t, env, "", "/usr/bin/git", "init", "-q", repo)
	run(t, env, "", "/usr/bin/git", "-C", repo, "remote", "add", "origin", "https://github.com/o/r.git")
	run(t, env, "", "/usr/bin/git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "--allow-empty", "-m", "x")
	run(t, env, `{"session_id": "s2", "cwd": "`+repo+`", "tool_name": "Bash", "tool_input": {"command": "git push"}}`,
		"/bin/sh", "-c", h.commands(".codex/hooks.json", "PostToolUse")[0])
	if got := h.read(".cache/ci-scope/sessions/s2.json"); !strings.Contains(got, "o/r") {
		t.Errorf("the push was recorded as %s", got)
	}
}
