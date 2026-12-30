// Which questions see the index of a hook.
package gitfiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// `git commit <file>` gives its hook an index of its own. Python listed the files with it, and its checks ran without it.
func TestOnlyTheFirstQuestionsOfARunSeeTheIndexOfAHook(t *testing.T) {
	root, index := t.TempDir(), filepath.Join(t.TempDir(), "index")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", os.DevNull)
	if err := os.WriteFile(filepath.Join(root, "a"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "a"}} {
		command := exec.Command("git", append([]string{"-C", root}, args...)...)
		command.Env = append(withoutHook(), "GIT_INDEX_FILE="+index)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	if err := os.Remove(filepath.Join(root, "a")); err != nil { // now only the index of the hook has it
		t.Fatal(err)
	}
	t.Setenv("GIT_INDEX_FILE", index)
	if listed, err := List(t.Context(), root); err != nil || listed != "a\x00" {
		t.Errorf("List: %q, %v", listed, err)
	}
	if asked, err := Ask(t.Context(), root, "ls-files"); err != nil || asked != "a" {
		t.Errorf("Ask: %q, %v", asked, err)
	}
	if output, err := Git(t.Context(), root, "ls-files"); err != nil || output != "" {
		t.Errorf("Git: %q, %v", output, err)
	}
}

// `git --glob-pathspecs commit` and the like give these to the hook; beside --literal-pathspecs git refuses to run.
func TestTheHooksKindOfPathsIsNotUsed(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", os.DevNull)
	if _, err := Git(t.Context(), root, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"[a]", "a"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"LITERAL", "GLOB", "NOGLOB", "ICASE"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("GIT_"+kind+"_PATHSPECS", "1")
			if output, err := Git(t.Context(), root, "ls-files", "-o", "--", "[a]"); err != nil || output != "[a]\n" {
				t.Errorf("Git: %q, %v", output, err)
			}
			if listed, err := List(t.Context(), root); err != nil || listed != "[a]\x00a\x00" {
				t.Errorf("List: %q, %v", listed, err)
			}
			if asked, err := Ask(t.Context(), root, "ls-files", "-o"); err != nil || asked != "[a]\na" {
				t.Errorf("Ask: %q, %v", asked, err)
			}
		})
	}
}
