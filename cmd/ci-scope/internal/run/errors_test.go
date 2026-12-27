// Runs that end without a result, and what a git hook makes of them.
package run

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

func TestARunThatCannotListTheFilesFails(t *testing.T) {
	w := newWorld(t)
	const text = failed + "cannot list the files of the repository: "
	w.slowGit(`case "$*" in *ls-files*) echo "fatal: no index" >&2; exit 128;; esac`)
	w.want(2, text+"fatal: no index\n", "")
	w.want(2, text+"fatal: no index\n", "", "--hook")
	w.slowGit(`case "$*" in *ls-files*) exit 3;; esac`)
	w.want(2, text+"git ls-files exited with 3\n", "")
	if w.exists("python.log") {
		t.Error("a check ran")
	}
	w.answers[configRoute] = refusing(404, "{}") // the server's answer decides what a hook does
	w.want(0, "", "", "--hook")
}

// A commit in a repository that is not registered does not wait for git's answers.
func TestAnErrorOfTheServerEndsTheGitWork(t *testing.T) {
	w := newWorld(t)
	w.slowGit(`case "$*" in *ls-files*) touch "$W/listing"; exec sleep 60;; esac`)
	w.answers[configRoute] = func(reply http.ResponseWriter) {
		w.until("git lists the files", func() bool { return w.exists("listing") })
		reply.WriteHeader(http.StatusNotFound)
	}
	start := time.Now()
	w.want(0, "", "", "--hook")
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("it took %s", took)
	}
}

func TestWithoutGitNothingPasses(t *testing.T) {
	w := newWorld(t)
	t.Setenv("PATH", w.bin)
	for _, args := range [][]string{{"--hook"}, {"--hook", "--repository", "a/b"}} {
		if code, stdout, _ := w.check(args...); code != 2 || !strings.HasPrefix(stdout, failed+"cannot run git: ") || !strings.Contains(stdout, "executable file not found") {
			t.Errorf("%q: exit %d, %q", args, code, stdout)
		}
	}
}

// A hook lets an unregistered repository through, and git answers "no remote" for a folder it cannot enter.
func TestAFolderThatCannotBeEnteredIsNotAnUnregisteredRepository(t *testing.T) {
	w := newWorld(t)
	for _, root := range []string{w.root + "/none", w.root + "/a b.txt", w.root + "/closed"} {
		if err := os.MkdirAll(w.root+"/closed", 0o600); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := w.check("--hook", "--root", root)
		if code != 2 || !strings.HasPrefix(stdout, failed+"stat "+root) || stderr != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", root, code, stdout, stderr)
		}
	}
}

func TestErrorsOfTheServer(t *testing.T) {
	w := newWorld(t)
	const unregistered = "this repository is not registered with CI Scope"
	w.answers[configRoute] = refusing(404, "{}")
	w.want(2, failed+unregistered+"\n", "")
	w.want(0, "", "", "--hook")
	w.answers[configRoute] = refusing(401, "{}")
	w.want(2, failed+"the server refused the request (401)\n", "")
	w.want(0, "", "CI Scope: skipped locally — the server refused the request (401); the pull request check still applies\n", "--hook")
	w.answers[configRoute] = func(reply http.ResponseWriter) { _, _ = io.WriteString(reply, `{"config":{"schema":1},"digest":"0"}`) }
	w.want(2, failed+"the config digest does not match; refusing to use it\n", "", "--hook")
	t.Setenv("CI_SCOPE_URL", "")
	t.Setenv("HOME", w.folder)
	const noDevice = "this device is not set up: missing "
	path := w.folder + "/.config/ci-scope/device.json"
	w.want(2, failed+noDevice+path+"\n", "")
	w.want(0, "", "CI Scope: skipped locally — "+noDevice+path+"; the pull request check still applies\n", "--hook")
	if w.exists("python.log") {
		t.Error("a check ran")
	}
}

func TestAConfigThatCannotBeUsedFailsBeforeAnyCheck(t *testing.T) {
	w := newWorld(t)
	for _, row := range []struct {
		field string
		value any
		want  string
	}{
		{"protectedFiles", nil, "'protectedFiles'"},
		{"version", nil, "'version'"},
		{"version", "7", "the project config has a wrong value for version"},
		{"schema", json.Number("2"), "unsupported project config schema"},
		{"lanes", nil, "'lanes'"},
	} {
		w.lanes("true", true)
		if w.config[row.field] = row.value; row.value == nil {
			delete(w.config, row.field)
		}
		w.want(2, failed+row.want+"\n", "", "--hook")
	}
	w.lanes("true", true)
	copied := w.copy
	w.copy += "-gone"
	w.want(2, failed+"the gates copy is missing: "+w.copy+"\n", "", "--hook")
	w.copy = "gates" // no home folder: it would be one of the folder the run was started in
	t.Chdir(w.folder)
	w.want(2, failed+"the gates copy is missing: gates\n", "", "--hook")
	w.copy = copied
	if w.exists("python.log") {
		t.Error("a check ran")
	}
}

func TestACrashOfTheProtectedFilesGateStopsTheCommit(t *testing.T) {
	w := newWorld(t)
	w.gates[0] = fakeGate{"protected-files", func(in gate.Input) result.Result {
		in.Activity(map[string]any{"step": "reading"})
		panic("index out of range")
	}}
	w.want(2, failed+"the gate protected-files crashed: index out of range\n", "", "--hook")
	if sent := w.sent.text.String(); w.exists("python.log") || sent != "" {
		t.Errorf("a check ran: %q, events %q", w.log("python.log"), sent)
	}
}

func TestACheckWhoseCommandsCannotBeMadeFailsTheRunUnlessAGateDoesIt(t *testing.T) {
	w := newWorld(t)
	w.lanes("echo ran >> $W/tests.log", true)
	w.config["lanes"].(map[string]any)["language"] = map[string]any{"enabled": true, "adapters": []any{"web"}}
	w.write("package-lock.json", "{}")
	w.write("package.json", `{"x":`+strings.Repeat("[", 11_000)+strings.Repeat("]", 11_000)+"}") // too deep for Go
	if code, stdout, _ := w.check("--hook"); code != 2 || !strings.HasPrefix(stdout, failed) || w.exists("python.log") || w.exists("tests.log") {
		t.Errorf("exit %d, %q; checks ran before: %q %q", code, stdout, w.log("python.log"), w.log("tests.log"))
	}
	w.gates = append(w.gates, passing("web-quality"))
	w.want(0, "CI Scope: PASSED — 7 of 7 checks passed\n", "")
}
