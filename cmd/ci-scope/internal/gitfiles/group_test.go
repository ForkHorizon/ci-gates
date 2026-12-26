// Signals for the run's process group.
package gitfiles

import (
	"os"
	"strings"
	"testing"
)

func TestGitIsNotInTheProcessGroupOfTheRun(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(folder+"/git", []byte("#!/bin/sh\necho $$ $(ps -o pgid= -p $$)\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder+":"+os.Getenv("PATH"))
	output, err := Git(t.Context(), folder, "status")
	if ids := strings.Fields(output); err != nil || len(ids) != 2 || ids[0] != ids[1] {
		t.Errorf("process and group %q, error %v", output, err)
	}
}
