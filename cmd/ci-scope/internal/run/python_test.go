// The interpreter of the Python gates when an app with the short system PATH starts a git hook.
package run

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestTheGatesRunWithThePythonBesideTheBinary(t *testing.T) {
	w := newWorld(t)
	if err := os.Mkdir(w.folder+"/.ci-scope", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(w.copy, w.folder+"/.ci-scope/gates"); err != nil {
		t.Fatal(err)
	}
	version := w.folder + "/version"
	if err := os.MkdirAll(version, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(os.Args[0], version+"/ci-scope"); err != nil { // the test binary is the check, see TestMain
		data, err := os.ReadFile(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(version+"/ci-scope", data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(version+"/ci-scope", w.folder+"/hook-program"); err != nil { // as in the hooks folder
		t.Fatal(err)
	}
	// A python3 of the short PATH, which no gate may start once there is a link.
	if err := os.Mkdir(w.folder+"/short", 0o700); err != nil {
		t.Fatal(err)
	}
	w.program("../short/python3", `echo short >> "$W/short.log"`)
	w.program("linked", `echo "$*" >> "$W/linked.log"`)
	check := func(linked, short bool, when string) {
		t.Helper()
		w.remove("linked.log")
		w.remove("short.log")
		run := exec.Command(w.folder + "/hook-program")
		run.Env = append(os.Environ(), mainHelper+"="+w.folder, "HOME="+w.folder, "PATH="+w.folder+"/short:/usr/bin:/bin")
		output, err := run.CombinedOutput()
		if err != nil || strings.Contains(w.log("linked.log"), "scripts/code-linter.py") != linked || (w.log("short.log") != "") != short {
			t.Errorf("%s: %v, linked %q, short %q\n%s", when, err, w.log("linked.log"), w.log("short.log"), output)
		}
	}
	check(false, true, "no link")
	if err := os.Symlink(w.bin+"/linked", version+"/python3"); err != nil {
		t.Fatal(err)
	}
	check(true, false, "a link")
	w.remove("bin/linked") // Python was removed since
	check(false, true, "a broken link")
}
