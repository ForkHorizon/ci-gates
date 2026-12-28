// Tests how the tests of a bare cargo test are listed.
package teststep

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

func TestListingScriptsEqualPython(t *testing.T) {
	t.Parallel()
	for _, row := range readGolden(t).Listings {
		var argv []string
		for _, word := range row[0].([]any) {
			argv = append(argv, word.(string))
		}
		if got := CargoListing(argv); got != row[1] {
			t.Errorf("%q: %q, want %q", argv, got, row[1])
		}
	}
}

func TestTheListedTotal(t *testing.T) {
	t.Parallel()
	const listing = `printf 'a: test\nb: test\n\n2 tests, 0 benchmarks\nc: test\n\n1 test, 1 benchmark\n'`
	for name, row := range map[string]struct {
		script string
		silent bool
		want   int // -1: none
	}{
		"tests and benches of every binary":   {script: listing, want: 4},
		"nobody listens":                      {script: listing, silent: true, want: -1},
		"it fails":                            {script: listing + "; exit 101", want: -1},
		"it says nothing":                     {script: "echo hello", want: -1},
		"no test at all":                      {script: "echo '0 tests, 0 benchmarks'", want: 0},
		"more than what is kept of an output": {script: `i=0; while [ $i -lt 700 ]; do echo "a_long_name_of_a_test_$i: test"; i=$((i+1)); [ $i = 1 ] && echo '1 test, 0 benchmarks'; done; echo '699 tests, 0 benchmarks'`, want: 700},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bin := t.TempDir()
			cargo := filepath.Join(bin, "cargo")
			if err := os.WriteFile(cargo, []byte("#!/bin/sh\necho \"$*\" > "+bin+"/args\n"+row.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			var events strings.Builder
			spec := command.Spec{Argv: []string{cargo, "test", "--all"}, Check: "c", Activity: &events}
			if row.silent {
				spec.Activity = nil
			}
			got := -1
			if total := CargoTotal(t.Context(), spec); total != nil {
				got = *total
			}
			args, _ := os.ReadFile(bin + "/args")
			if got != row.want || (string(args) == "test --all -- --list\n") == row.silent || events.Len() > 0 {
				t.Errorf("%d, want %d, cargo got %q, events %s", got, row.want, args, &events)
			}
		})
	}
}

func TestALaterCargoTestIsFound(t *testing.T) {
	t.Parallel()
	const script = "export A='cargo tests'; cargo test" // what Python makes of it: the same, listed
	if got := CargoListing([]string{"/bin/sh", "-c", script}); got != script+" -- --list" {
		t.Errorf("%q", got)
	}
}
