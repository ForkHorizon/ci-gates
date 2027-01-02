// The upgrade and the rollback when nothing interrupts them.
package upgrade

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpgradeAndRollback(t *testing.T) {
	w := newWorld(t)
	old, sha := w.oldInstall(), w.git(w.gates, "rev-parse", "HEAD")
	if got, want := w.must(), "CI Scope: upgraded hooks to "+sha[:7]+" (rollback: ci-scope upgrade --rollback)\n"; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
	if got := w.read("out/builds"); !strings.HasPrefix(got, "build -trimpath -ldflags -X main.installMarker=ci-scope-managed-hook -o "+w.bin) || !strings.HasSuffix(got, " ./cmd/ci-scope\n") {
		t.Errorf("go %s", got)
	}
	script := entry{data: []byte(w.read(".ci-scope/gates/scripts/hooks/ci-scope-hook")), mode: 0o755}
	wrapper := "#!/bin/sh\n# ci-scope-managed-hook\ncli=" + w.hooks + "/ci-scope\nif [ ! -x \"$cli\" ]; then\n" +
		"  echo \"" + strings.TrimSpace(strings.ReplaceAll(cannotRun, "HOME/hooks/ci-scope", "$cli")) + "\" >&2\n  exit 126\nfi\nexec \"$cli\" check \"$@\"\n"
	first := hookSet{"pre-commit": script, "pre-push": script, "ci-scope": {link: w.bin + "/" + sha + "/ci-scope"}, "ci-scope-check": {data: []byte(wrapper), mode: 0o755}}
	w.same(first, "after the upgrade")
	if got := w.must(); got != "CI Scope: hooks are already at "+sha[:7]+"\n" {
		t.Errorf("printed %q", got)
	}
	if got := strings.Count(w.read("out/builds"), "\n"); got != 1 {
		t.Errorf("%d builds of one commit", got)
	}
	w.must("--rollback") // the second upgrade changed nothing, so this is still the install before the first
	w.same(old, "after the rollback")
	w.must("--rollback")
	w.same(first, "after the second rollback")

	w.version("two")
	w.must()
	second := w.set()
	if second["ci-scope"].link == first["ci-scope"].link {
		t.Error("the second version is not in use")
	}
	w.must("--rollback")
	w.same(first, "after the rollback of the second version")
	w.must("--rollback")
	w.same(second, "after going forward again")
}

func TestTheRealGoBuildsTheCopy(t *testing.T) {
	cache, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	t.Setenv("GOCACHE", strings.TrimSpace(string(cache)))
	w.remove("path/go")
	w.oldInstall()
	copied := filepath.Join(w.home, "another copy")
	w.write("another copy/go.mod", "module example.com/fake\n\ngo 1.24\n")
	w.write("another copy/scripts/hooks/ci-scope-hook", "#!/bin/sh\n")
	w.write("another copy/cmd/ci-scope/main.go", "package main\n\nimport \"os\"\n\nvar installMarker string\n\nfunc main() {\n\tif os.Getenv(\"CI_SCOPE_INSTALL_CHECK\") == \"1\" {\n\t\tprintln2(installMarker)\n\t}\n}\n\nfunc println2(s string) { _, _ = os.Stdout.WriteString(s + \"\\n\") }\n")
	w.git(copied, "init", "-q")
	w.git(copied, "add", ".")
	w.git(copied, "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "one")
	t.Setenv("GIT_DIR", "/nowhere") // as in a hook: the copy is read and built all the same
	w.must("--gates", copied)
	command := exec.Command(filepath.Join(w.hooks, "ci-scope"))
	command.Env = append(os.Environ(), "CI_SCOPE_INSTALL_CHECK=1")
	if output, err := command.Output(); err != nil || string(output) != marker+"\n" {
		t.Errorf("the installed binary prints %q, %v", output, err)
	}
}

func TestRollbackWithABrokenBinary(t *testing.T) {
	for name, broken := range map[string]func(w world, sha string){
		"corrupt": func(w world, sha string) { w.write(".ci-scope/bin/"+sha+"/ci-scope", "garbage") },
		"missing": func(w world, sha string) { w.remove(".ci-scope/bin/" + sha) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			old, sha := w.oldInstall(), w.git(w.gates, "rev-parse", "HEAD")
			w.must()
			upgraded := w.set()
			broken(w, sha)
			w.must("--rollback")
			w.same(old, "after the rollback")
			w.must() // builds the broken version anew
			w.same(upgraded, "after the repair")
			if err := usable(t.Context(), filepath.Join(w.hooks, "ci-scope")); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTheOldestVersionsAreRemoved(t *testing.T) {
	w := newWorld(t)
	w.oldInstall()
	folder := func(sha string) string { return filepath.Join(w.bin, sha) }
	var versions []string
	for i, name := range []string{"pinned", "before", "wanted", "b", "c", "d", "e"} {
		sha := w.version(name)
		versions = append(versions, sha)
		w.write(".ci-scope/bin/"+sha+"/ci-scope", binaryStub+"# "+name+"\n")
		made := time.Now().Add(time.Duration(i-10) * time.Hour)
		if err := os.Chtimes(folder(sha), made, made); err != nil {
			t.Fatal(err)
		}
	}
	w.write(agentPlist, "<key>CI_SCOPE_GATES_SHA</key>\n<string>"+versions[0]+"</string>")
	w.write(".ci-scope/bin/notes/mine", "")
	if err := os.Symlink(w.store().binary(versions[1]), filepath.Join(w.home, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(w.home, "link"), filepath.Join(w.hooks, "ci-scope")); err != nil {
		t.Fatal(err)
	}
	w.git(w.gates, "checkout", "-q", versions[2]) // a version that is there already, older than the ones that go
	w.must()
	for _, test := range []struct {
		sha  string
		kept bool
	}{{versions[0], true}, {versions[1], true}, {versions[2], true}, {versions[3], false}, {versions[4], false}, {versions[5], true}, {versions[6], true}, {"notes", true}} {
		if _, err := os.Stat(folder(test.sha)); (err == nil) != test.kept {
			t.Errorf("%s: kept = %v, want %v", test.sha, err == nil, test.kept)
		}
	}
}

func (w world) store() store { return store{w.bin, w.hooks} }
