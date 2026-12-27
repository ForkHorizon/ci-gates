// The program as it is wired for real: only the gates that are not in Go yet are fakes.
package run

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

const mainHelper = "CI_SCOPE_RUN_MAIN_TEST"

func TestMainRunsTheGatesOfTheCopyInTheHomeFolderAndTellsTheAgent(t *testing.T) {
	w := newWorld(t)
	w.gate("code-linter", "echo from the copy; exit 1")
	if err := os.Mkdir(w.folder+"/.ci-scope", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(w.copy, w.folder+"/.ci-scope/gates"); err != nil {
		t.Fatal(err)
	}
	run := exec.Command(os.Args[0])
	run.Env = append(os.Environ(), mainHelper+"="+w.folder, "HOME="+w.folder, "CI_SCOPE_ACTIVITY=1")
	var stdout, stderr strings.Builder
	run.Stdout, run.Stderr = &stdout, &stderr
	_ = run.Run()
	if code := run.ProcessState.ExitCode(); code != 1 || stdout.String() != failed+"code-linter: from the copy\n" {
		t.Errorf("exit %d, %q", code, stdout.String())
	}
	if calls := w.log("python.log"); strings.Count(calls, w.folder+"/.ci-scope/gates/scripts/") != strings.Count(calls, "\n") {
		t.Errorf("gates of another folder: %q", calls)
	}
	for _, event := range []string{`@@activity {"plan":["protected-files",`, `@@activity {"check":"project-tests","state":"passed"}`} {
		if !strings.Contains(stderr.String(), event) {
			t.Errorf("no %s in %q", event, stderr.String())
		}
	}
}
