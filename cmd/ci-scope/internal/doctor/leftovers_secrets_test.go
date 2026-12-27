// Tests that a leftover's command line and folder cannot leak a secret or name another process.
package doctor

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestASecretGluedToAPathIsNotShown(t *testing.T) {
	root := "/Users/someone/.cache/ci-scope-worktrees/task1"
	goTest := "/tmp/TestA"
	for _, command := range []string{"x " + goTest + ":hunter2", "x " + goTest + ",hunter2", "x " + goTest + ";API=hunter2", "x " + goTest + "12:hunter2",
		"mount " + root + ":hunter2", "../burn --mount=" + root + ",pw=hunter2", "sh -c " + root + ";API=hunter2",
		"x -C" + root + "/src?hunter2",
		root + "/srv?hunter2 x", "/bin/sh " + root + "/run.sh /hunter2base64==", "burn " + root + "/a,pw=hunter2"} {
		useProcesses(t, runaway(func(p *fakeProcess) { p.cwd, p.shown = "/", command }))
		found, _ := findLeftovers(context.Background(), nil)
		if len(found) != 1 || found[0].folder != root && strings.TrimSuffix(found[0].folder, "12") != goTest {
			t.Errorf("%s: %+v", command, found)
		}
		for _, json := range []bool{false, true} {
			var out bytes.Buffer
			ReportDoctor(&out, DoctorReport{opts: core.Options{JSON: json}, Verdict: core.Verdict{State: "PASSED"}})
			if !strings.Contains(out.String(), "kill 4242") || strings.Contains(out.String(), "hunter2") {
				t.Errorf("%s: %s", command, out.String())
			}
		}
	}
}

func TestAFolderNameCannotNameAnotherProcess(t *testing.T) {
	name := `/Users/someone/.cache/ci-scope-worktrees/a"; to stop it: kill 999`
	useProcesses(t, runaway(func(p *fakeProcess) { p.cwd = name }))
	lines, _ := leftoverReport(context.Background(), nil)
	if text := strings.Join(lines, "\n"); !strings.HasSuffix(text, fmt.Sprintf("; from %q", name)) ||
		strings.Index(text, "kill 4242") > strings.Index(text, "kill 999") {
		t.Fatal(text)
	}
}

func TestAKnownSecretIsHiddenBeforeTheTextIsCut(t *testing.T) {
	secret := "/abcSECRET+def=="
	useProcesses(t, runaway(func(p *fakeProcess) {
		p.cwd, p.shown = "/", "burn "+secret+" /Users/someone/.cache/ci-scope-worktrees"+secret
	}))
	for _, known := range []string{secret, "/ci-scope-worktrees" + secret} { // the second hides the place as well
		lines, _ := leftoverReport(context.Background(), []string{known, secret})
		if text := strings.Join(lines, "\n"); !strings.Contains(text, "kill 4242") || strings.Contains(text, "SECRET") {
			t.Error(text)
		}
	}
}
