// The gate on small git repositories. testdata/states.json has the items the Python run path gave for the same ones.
package protectedfiles

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// state is a repository: First is committed, then the disk is changed to Then, then the git commands run.
type state struct {
	Name        string
	First, Then map[string]*entry
	Git         [][]string
	Patterns    []any
	Baseline    []gate.File
	Approved    []gate.File
	Detail      string
}

func readJSON(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err == nil {
		err = json.Unmarshal(raw, into)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestEveryStateOfARepositoryGivesPythonsItem(t *testing.T) {
	t.Parallel()
	var golden struct {
		First    map[string]*entry
		Patterns []any
		Baseline []gate.File
		States   []state
	}
	readJSON(t, "states.json", &golden)
	if len(golden.States) < 65 {
		t.Fatalf("%d states", len(golden.States))
	}
	for _, row := range golden.States {
		if row.Patterns == nil {
			row.Patterns = golden.Patterns
		}
		if row.Baseline == nil {
			row.Baseline = golden.Baseline
		}
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			p := project{t, t.TempDir()}
			p.git("init", "-q", "-b", "main")
			p.put(golden.First)
			p.put(row.First)
			p.git("add", "-A")
			p.git("commit", "-qm", "c")
			p.put(row.Then)
			for _, command := range row.Git {
				p.git(command...)
			}
			wantItem(t, p.input(row), row.Detail)
		})
	}
}

// input is what a run tells the gate about the project.
func (p project) input(row state) gate.Input {
	p.Helper()
	files, err := gitfiles.Listed(p.Context(), p.root, nil)
	if err != nil {
		p.Fatal(err)
	}
	return gate.Input{
		Root: p.root, Files: files, Config: map[string]any{"protectedFiles": row.Patterns},
		Baseline: row.Baseline, Approved: row.Approved,
	}
}

func wantItem(t *testing.T, in gate.Input, detail string) {
	t.Helper()
	want := result.Result{ID: "protected-files", Status: result.Passed, Detail: detail}
	if detail != "" {
		want.Status = result.Failed
	}
	if got := (Gate{}).Run(t.Context(), in); got != want {
		t.Errorf("%+v\nwant %+v", got, want)
	}
}
