// Tests what environment a command gets.
package command

import (
	"io"
	"slices"
	"strings"
	"testing"
)

func TestTheGivenEnvironmentIsExact(t *testing.T) {
	t.Setenv("KEEP", "1")
	list := []string{"/usr/bin/env"}
	expect(t, Run(t.Context(), Spec{Argv: list, Env: []string{"A=1", "GIT_DIR=/x"}, Activity: io.Discard}), 0, OK, "A=1\nGIT_DIR=/x\n")
	expect(t, Run(t.Context(), Spec{Argv: list, Env: []string{}}), 0, OK, "")
}

func TestACheckDoesNotSeeTheRepositoryOfAGitHook(t *testing.T) {
	names := strings.Fields(`GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR GIT_DIR GIT_GRAFT_FILE GIT_IMPLICIT_WORK_TREE
		GIT_INDEX_FILE GIT_INTERNAL_SUPER_PREFIX GIT_NO_REPLACE_OBJECTS GIT_OBJECT_DIRECTORY GIT_PREFIX
		GIT_REPLACE_REF_BASE GIT_SHALLOW_FILE GIT_WORK_TREE`)
	if len(names) != 13 {
		t.Fatal(len(names))
	}
	for _, name := range names {
		t.Setenv(name, "/somewhere/.git")
	}
	t.Setenv("KEEP", "1")
	t.Setenv("GIT_AUTHOR_NAME", "kept too")
	got := Run(t.Context(), Spec{Argv: []string{"/usr/bin/env"}})
	lines := strings.Split(got.Output, "\n")
	if strings.Contains(got.Output, "/somewhere") || !slices.Contains(lines, "KEEP=1") || !slices.Contains(lines, "GIT_AUTHOR_NAME=kept too") {
		t.Errorf("%s", got.Output)
	}
}

func TestToolsReportProgressOnlyWhileListenedTo(t *testing.T) {
	t.Parallel()
	cargo, pytest := []string{"cargo", "test"}, []string{"/bin/sh", "-c", "python3 -m pytest tests"}
	bar := []string{"CARGO_TERM_PROGRESS_WHEN=always", "CARGO_TERM_PROGRESS_WIDTH=200"}
	for name, row := range map[string]struct {
		spec Spec
		base []string
		want []string // after base
	}{
		"nobody listens":  {Spec{Argv: pytest, Scripts: "/g"}, []string{"A=1"}, nil},
		"cargo":           {Spec{Argv: cargo, Scripts: "/g", Activity: io.Discard}, []string{"A=1"}, bar},
		"cargo's own":     {Spec{Argv: cargo, Activity: io.Discard}, []string{"CARGO_TERM_PROGRESS_WHEN=never"}, bar[1:]},
		"pytest":          {Spec{Argv: pytest, Scripts: "/g", Activity: io.Discard}, nil, append(slices.Clone(bar), "CI_SCOPE_PYTEST_PROGRESS=1", "PYTHONPATH=/g", "PYTEST_ADDOPTS=-p ci_scope_pytest_progress")},
		"pytest's own":    {Spec{Argv: pytest, Scripts: "/g", Activity: io.Discard}, []string{"PYTHONPATH=/a:/b", "PYTEST_ADDOPTS=-q"}, append(slices.Clone(bar), "CI_SCOPE_PYTEST_PROGRESS=1", "PYTHONPATH=/g:/a:/b", "PYTEST_ADDOPTS=-q -p ci_scope_pytest_progress")},
		"no gates folder": {Spec{Argv: pytest, Activity: io.Discard}, nil, bar},
	} {
		if got := environment(row.spec, row.base); !slices.Equal(got, append(slices.Clone(row.base), row.want...)) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestExtraVariablesAreOnTopOfTheEnvironmentOfACheck(t *testing.T) {
	t.Parallel()
	spec := Spec{Argv: []string{"cargo", "test"}, Extra: []string{"A=2", "CARGO_TERM_PROGRESS_WHEN=never"}, Activity: io.Discard}
	want := []string{"A=1", "B=1", "A=2", "CARGO_TERM_PROGRESS_WHEN=never", "CARGO_TERM_PROGRESS_WIDTH=200"}
	if got := environment(spec, []string{"A=1", "GIT_DIR=/hook/.git", "B=1"}); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	got := Run(t.Context(), Spec{Argv: []string{"/bin/sh", "-c", `echo "$A ${PATH:+path}"`}, Extra: []string{"A=1", "A=2"}})
	if got.Output != "2 path\n" {
		t.Errorf("the command sees %q", got.Output)
	}
}

func TestACommandIsNotToldThatTheCheckoutIsDisposable(t *testing.T) {
	t.Setenv(Disposable, "1")
	if got := Run(t.Context(), Spec{Argv: []string{"/usr/bin/env"}}); got.Code != 0 || strings.Contains(got.Output, Disposable) {
		t.Errorf("%+v", got)
	}
}
