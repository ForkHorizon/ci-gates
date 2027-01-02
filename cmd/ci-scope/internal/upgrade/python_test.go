// The interpreter that an upgrade links beside the binary.
package upgrade

import (
	"os"
	"strings"
	"testing"
)

func TestAnUpgradeLinksThePythonOfItsPath(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	link := w.bin + "/" + w.git(w.gates, "rev-parse", "HEAD") + "/python3"
	if got := w.must(); strings.Contains(got, "warning") {
		t.Errorf("printed %s", got)
	}
	if got, err := os.Readlink(link); got != w.home+"/path/python3" || err != nil {
		t.Errorf("the link is %q, %v", got, err)
	}
	t.Setenv("RECENT", "False")
	if got := w.must(); !strings.Contains(got, "warning: "+w.home+"/path/python3 is older than Python 3.11") {
		t.Errorf("an old Python: printed %s", got)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	w.write("path/python3", "#!/bin/sh\nexit 1\n")
	if got := w.must(); !strings.Contains(got, "warning: no working python3 on PATH") || w.exists(strings.TrimPrefix(link, w.home)) {
		t.Errorf("no Python: printed %s", got)
	}
	w.version("two") // a version with the link, and back to the one without
	w.write("path/python3", pythonStub)
	w.must()
	w.must("--rollback")
	w.checked()
}

func TestTheRealPythonNamesItself(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	w.remove("path/python3")
	w.must()
	link := w.bin + "/" + w.git(w.gates, "rev-parse", "HEAD") + "/python3"
	if target, err := os.Readlink(link); err != nil || !strings.HasPrefix(target, "/") || strings.HasPrefix(target, w.home) {
		t.Errorf("the link is %q, %v", target, err)
	}
	if info, err := os.Stat(link); err != nil || info.Mode()&0o100 == 0 {
		t.Errorf("the link does not lead to a program: %v", err)
	}
}
