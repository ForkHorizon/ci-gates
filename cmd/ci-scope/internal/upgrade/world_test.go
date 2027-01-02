// A temporary home with a ci-gates copy, the hooks of install_hooks.py and a repository to commit in.
package upgrade

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const (
	// Stands in for the go command: it "builds" a shell script that says which version it is.
	goStub = `#!/bin/sh
echo "$*" >>"$OUT/builds"
if [ -e "$OUT/fail" ]; then echo "no such package" >&2; exit 1; fi
if [ -e "$OUT/move" ]; then echo moved >version; git -c core.hooksPath=/dev/null commit -q -a -m moved; fi
if [ -e "$OUT/edit" ]; then echo edited >version; fi
if [ -e "$OUT/foreign" ]; then echo "echo mine" >"$HOME/hooks/pre-commit"; fi
while [ "$1" != -o ]; do shift; done
if [ -e "$OUT/hang" ]; then echo half >"$2"; echo $$ >"$OUT/pid"; mv "$OUT/pid" "$OUT/building"; exec sleep 100; fi
{ cat "$OUT/binary"; echo "# $(cat version)"; } >"$2"
`
	binaryStub = `#!/bin/sh
if [ "${CI_SCOPE_INSTALL_CHECK:-}" = 1 ]; then echo ci-scope-managed-hook; exit 0; fi
if [ "$1" != check ]; then exit 2; fi
if [ "$2" = --help ]; then exit 0; fi
echo "go $(tail -1 "$0"):" "$@" >>"$OUT/ran"
`
	pythonWrapper = "#!/bin/sh\n# exec python3 scripts/ci_scope_cli.py\necho python: \"$@\" >>\"$OUT/ran\"\n"
	// Names itself when an upgrade asks; anything else it is asked to run, also with -c, it writes down.
	pythonStub = `#!/bin/sh
if [ "$*" = "-c import sys; print(sys.version_info >= (3, 11)); print(sys.executable)" ]; then echo "${RECENT:-True}"; echo "$HOME/path/python3"; exit; fi
echo "python3 $*" >>"$OUT/ran"
`
	// The ci-scope of an old install has no check command.
	oldBinary = "#!/bin/sh\n# ci-scope-managed-hook\necho old: \"$@\" >>\"$OUT/ran\"\nexit 2\n"
)

type world struct {
	t                            *testing.T
	home, out, gates, hooks, bin string
}

// A copy of the test binary with this variable is the command itself, for the tests that kill it.
func init() {
	args, asked := os.LookupEnv("UPGRADE_TEST_ARGS")
	if !asked {
		return
	}
	left, _ := strconv.Atoi(os.Getenv("UPGRADE_TEST_KILL_AT"))
	reached = func() {
		if left--; left == 0 {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}
	os.Exit(Main(context.Background(), strings.Fields(args), os.Stdout, os.Stderr))
}

func newWorld(t *testing.T) world {
	t.Helper()
	for _, entry := range os.Environ() {
		if name, value, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "CI_SCOPE") || name == "XDG_CONFIG_HOME" {
			t.Setenv(name, value) // restored after the test
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	real, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	w := world{t, home, filepath.Join(home, "out"), filepath.Join(home, ".ci-scope/gates"), filepath.Join(home, "hooks"), filepath.Join(home, ".ci-scope/bin")}
	t.Setenv("HOME", home)
	t.Setenv("OUT", w.out)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("PATH", filepath.Join(home, "path")+":"+strings.TrimSpace(string(real))+":"+os.Getenv("PATH"))
	w.write(".gitconfig", "[user]\nname = t\nemail = t@t\n[gc]\nauto = 0\n[maintenance]\nauto = false\n[core]\nhooksPath = "+w.hooks+"\n")
	w.write("path/go", goStub)
	w.write("path/python3", pythonStub)
	w.write("out/binary", binaryStub)
	script, err := os.ReadFile("../../../../scripts/hooks/ci-scope-hook")
	if err != nil {
		t.Fatal(err)
	}
	w.write(".ci-scope/gates/scripts/hooks/ci-scope-hook", string(script))
	w.git(w.gates, "init", "-q")
	w.version("one")
	w.git(home, "init", "-q", "repo")
	return w
}

// oldInstall puts the files there that install_hooks.py wrote before task 266.
func (w world) oldInstall() hookSet {
	w.t.Helper()
	hook, err := os.ReadFile("testdata/hook-before-task-266")
	if err != nil {
		w.t.Fatal(err)
	}
	for name, text := range map[string]string{"pre-commit": string(hook), "pre-push": string(hook), "ci-scope-check": pythonWrapper, "ci-scope": oldBinary} {
		w.write("hooks/"+name, text)
	}
	if err := os.Chmod(filepath.Join(w.hooks, "pre-push"), 0o700); err != nil { // one that a rollback has to put back
		w.t.Fatal(err)
	}
	return w.set()
}

// version commits a new state of the ci-gates copy, with a hook script of its own, and returns the commit.
func (w world) version(name string) string {
	w.t.Helper()
	const script = ".ci-scope/gates/scripts/hooks/ci-scope-hook"
	w.write(script, w.read(script)+"# "+name+"\n")
	w.write(".ci-scope/gates/version", name)
	w.git(w.gates, "add", ".")
	w.git(w.gates, "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", name)
	return w.git(w.gates, "rev-parse", "HEAD")
}

func (w world) write(name, text string) {
	w.t.Helper()
	path := filepath.Join(w.home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		w.t.Fatal(err)
	}
}

func (w world) read(name string) string {
	data, err := os.ReadFile(filepath.Join(w.home, name))
	if err != nil && !os.IsNotExist(err) {
		w.t.Fatal(err)
	}
	return string(data)
}

func (w world) remove(names ...string) {
	w.t.Helper()
	for _, name := range names {
		if err := os.RemoveAll(filepath.Join(w.home, name)); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w world) git(folder string, args ...string) string {
	w.t.Helper()
	command := exec.CommandContext(w.t.Context(), "git", args...)
	command.Dir = folder
	output, err := command.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// run is the command in this process: its exit code and all it printed.
func (w world) run(args ...string) (int, string) {
	var output bytes.Buffer
	code := Main(w.t.Context(), args, &output, &output)
	return code, output.String()
}

func (w world) must(args ...string) string {
	w.t.Helper()
	code, output := w.run(args...)
	if code != 0 {
		w.t.Fatalf("upgrade %v: exit %d\n%s", args, code, output)
	}
	return output
}

// refused runs the command, which has to say this, exit with 2 and leave the hooks alone.
func (w world) refused(text string, args ...string) {
	w.t.Helper()
	before := w.set()
	if code, output := w.run(args...); code != 2 || !strings.Contains(output, text) {
		w.t.Errorf("upgrade %v: exit %d, want 2 and %q\n%s", args, code, text, output)
	}
	w.same(before, "after a refusal")
}

func (w world) set() hookSet { return w.setIn(w.hooks) }

func (w world) setIn(folder string) hookSet {
	w.t.Helper()
	set, err := readSet(folder)
	if err != nil {
		w.t.Fatal(err)
	}
	return set
}

func (w world) same(want hookSet, when string) {
	w.t.Helper()
	got := w.set()
	for _, name := range fileNames {
		if g, n := got[name], want[name]; g.link != n.link || g.mode != n.mode || !bytes.Equal(g.data, n.data) {
			w.t.Errorf("%s: %s is %v %q %.60q, want %v %q %.60q", when, name, g.mode, g.link, g.data, n.mode, n.link, n.data)
		}
	}
	if len(got) != len(want) {
		w.t.Errorf("%s: %d files, want %d", when, len(got), len(want))
	}
}

// process is the command in a process of its own; killAt is the change on the disk after which it is killed, 0 for none.
func (w world) process(killAt int, args string) *exec.Cmd {
	command := exec.Command(os.Args[0])
	command.Env = append(os.Environ(), "UPGRADE_TEST_ARGS="+args, "UPGRADE_TEST_KILL_AT="+strconv.Itoa(killAt))
	return command
}

func (w world) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(w.home, name))
	return err == nil
}
