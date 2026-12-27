// The four gates ported from Python on small git repositories: which files they look at, open and report.
package gate_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/agentdocs"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/fileroles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/textduplicates"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/textforbidden"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

func TestMain(m *testing.M) {
	for _, entry := range os.Environ() { // a hook's GIT_* variables must not reach the temporary repositories
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		_ = os.Setenv(name, value)
	}
	os.Exit(m.Run())
}

var (
	block = numbered("value")
	other = numbered("other")
	// ported has a file that only this gate reports: its name, its text, and what is said about it after the path.
	ported = []struct {
		gate             gate.Gate
		name, text, says string
	}{
		{textforbidden.Gate{}, "x.ts", "// Runs.\ntry { run() } catch {}\n", ":2 no-empty-catch"},
		{textduplicates.Gate{}, "copy.py", "'''A copy.'''\n" + block, ":2 duplicates: source.py:2-13"},
		{fileroles.Gate{}, "plain.py", "x = 1\n", ":1 missing-file-header"},
		{agentdocs.Gate{}, "AGENTS.md", "Done 2026-03-03\n", ":1 no-date"},
	}
	forbidden, copies, roles, docs = ported[0], ported[1], ported[2], ported[3]

	worktree  = gitfiles.Changes{}
	committed = gitfiles.Changes{Committed: true, Base: "HEAD~1", Head: "HEAD"}
)

// numbered is twelve lines of code.
func numbered(name string) string {
	var text strings.Builder
	for number := range 12 {
		_, _ = fmt.Fprintf(&text, "%s_%d = compute(%d)\n", name, number, number)
	}
	return text.String()
}

type repository struct {
	*testing.T
	root   string
	listed []string // the run's list of files; git is asked without one
	ignore []string
}

func newRepository(t *testing.T) *repository {
	t.Helper()
	r := &repository{T: t, root: filepath.Join(t.TempDir(), "repo")}
	if err := os.Mkdir(r.root, 0o700); err != nil {
		t.Fatal(err)
	}
	r.git("init", "-q")
	r.write(".gitignore", "ignored/\n")
	r.write("source.py", "\"\"\"The tracked original.\"\"\"\n"+block)
	r.commit()
	return r
}

func (r *repository) git(args ...string) string { return r.gitWith("", args...) }

func (r *repository) gitWith(stdin string, args ...string) string {
	r.Helper()
	command := exec.Command("git", append([]string{"-C", r.root}, args...)...)
	command.Stdin = strings.NewReader(stdin)
	output, err := command.CombinedOutput()
	if err != nil {
		r.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func (r *repository) commit() {
	r.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "change")
}

func (r *repository) write(name, text string) {
	r.Helper()
	path := filepath.Join(r.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		r.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		r.Fatal(err)
	}
}

// bad writes the file each gate reports into a folder.
func (r *repository) bad(folder string) {
	r.Helper()
	for _, each := range ported {
		r.write(folder+"/"+each.name, each.text)
	}
}

// index adds a file to git only, as a commit made on Linux has it. The name goes through stdin: on a Mac git composes the
// letters of its arguments.
func (r *repository) index(name, text string) {
	r.Helper()
	id := r.gitWith(text, "hash-object", "-w", "--stdin")
	r.gitWith("100644 "+id+"\t"+name+"\x00", "update-index", "-z", "--index-info")
}

// checkout commits the index and writes its files to the disk.
func (r *repository) checkout() {
	r.Helper()
	r.git("commit", "-qm", "made on Linux")
	r.git("checkout", "-q", "--force", "--detach", "HEAD")
}

// closed makes files that fail the gate that opens them.
func (r *repository) closed(names ...string) {
	r.Helper()
	if os.Getuid() == 0 {
		r.Skip("root can open every file") // allow-skip: no file is closed to root
	}
	for _, name := range names {
		if err := os.Chmod(filepath.Join(r.root, name), 0); err != nil {
			r.Fatal(err)
		}
	}
}

func (r *repository) has(name string) bool {
	_, err := os.Stat(filepath.Join(r.root, name))
	return err == nil
}

func (r *repository) run(checked gate.Gate, changes gitfiles.Changes) result.Result {
	r.Helper()
	return checked.Run(r.Context(), gate.Input{
		Root: r.root, MinLines: 10,
		Ignore:   r.ignore,
		Activity: func(map[string]any) {},
		Project:  gitfiles.NewProject(r.Context(), r.root, r.listed, changes),
	})
}

// passes wants no finding.
func (r *repository) passes(checked gate.Gate, changes gitfiles.Changes) {
	r.Helper()
	if got := r.run(checked, changes); got != (result.Result{ID: checked.ID(), Status: result.Passed}) {
		r.Errorf("%s: %+v, want a pass", checked.ID(), got)
	}
}

// reports wants exactly these findings, three at most, without their messages.
func (r *repository) reports(checked gate.Gate, changes gitfiles.Changes, want ...string) {
	r.Helper()
	got := r.run(checked, changes)
	found := strings.Split(got.Detail, "; ")
	same := got.ID == checked.ID() && got.Status == result.Failed && len(found) == len(want) && !strings.HasSuffix(got.Detail, " more)")
	for at := 0; same && at < len(want); at++ {
		same = strings.HasPrefix(found[at]+": ", want[at]+": ")
	}
	if !same {
		r.Errorf("%s: %+v\nwant %q", checked.ID(), got, want)
	}
}

// fails wants an error of the check itself, which has no finding.
func (r *repository) fails(checked gate.Gate, changes gitfiles.Changes, want string) {
	r.Helper()
	if got := r.run(checked, changes); got.Status != result.Failed || !strings.Contains(got.Detail, checked.ID()+": ") || !strings.Contains(got.Detail, want) {
		r.Errorf("%s: %+v, want an error with %q", checked.ID(), got, want)
	}
}
