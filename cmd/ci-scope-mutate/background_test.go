// Tests the priority of the go commands that a run starts.
package main

import (
	"io"
	"slices"
	"testing"
)

func TestGoRunsBehindEverythingElseUnlessToldNotTo(t *testing.T) {
	if got, want := goCommand(t.Context(), ".", "test", "./...").Args, []string{"/usr/bin/nice", "-n", "20", "go", "test", "./..."}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	before := background
	t.Cleanup(func() { background = before })
	// The package does not exist: the run ends before any test, but after its options.
	for _, more := range [][]string{nil, {"--full-priority"}} {
		execute(t.Context(), append([]string{"--pkg", t.TempDir() + "/none", "--out", t.TempDir() + "/out"}, more...), io.Discard, io.Discard)
		want := []string{"go", "version"}
		if more == nil {
			want = append(slices.Clone(before), want...)
		}
		if got := goCommand(t.Context(), ".", "version").Args; !slices.Equal(got, want) {
			t.Errorf("%q: %q", more, got)
		}
	}
}
