// A project, a CI Scope server and programs for tests of whole runs. The programs are shell scripts on the PATH, so these
// tests share the environment and are not parallel.
package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/hold"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/server"
)

const (
	configRoute   = "/api/ci/v2/projects/config"
	baselineRoute = "/api/ci/v2/projects/baseline"
	approvedRoute = "/api/ci/v2/changes/test-approved"
	statusRoute   = "/api/ci/v2/changes/status"
)

func TestMain(m *testing.M) {
	for _, entry := range os.Environ() { // a hook's GIT_* variables must not reach the temporary repositories
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	if folder := os.Getenv(stopHelper); folder != "" {
		stopped(folder)
	}
	if folder := os.Getenv(mainHelper); folder != "" {
		gates = append(gate.Registry{passing("protected-files"), passing("test-protection")}, gates...)
		os.Exit(Main([]string{"--root", folder + "/project"}, os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// world is everything a run touches.
type world struct {
	t       *testing.T
	folder  string // the programs write their logs here
	root    string // the project
	bin     string // first on the PATH
	copy    string // the gates copy
	realGit string
	gates   gate.Registry
	sent    lines // the "@@activity" lines

	mu      sync.Mutex
	config  map[string]any
	answers map[string]func(w http.ResponseWriter) // instead of the usual answer of a route
	asked   []string                               // every request, "/route?query"
}

// newWorld has a project whose config enables the four code rules and one test command, "true".
func newWorld(t *testing.T) *world {
	t.Helper()
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	w := &world{
		realGit: realGit,
		t:       t, folder: folder, root: folder + "/project", bin: folder + "/bin", copy: folder + "/gates",
		gates: gate.Registry{
			passing("protected-files"), passing("test-protection"),
			passing("forbidden-constructs"), passing("duplicate-blocks"), passing("file-roles"), passing("agent-docs-stable"),
		}, answers: map[string]func(http.ResponseWriter){},
	}
	for _, name := range []string{w.root, w.bin, w.copy + "/scripts"} {
		if err := os.MkdirAll(name, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.lanes("true", true)
	w.git("init", "-q", "-b", "main")
	w.git("remote", "add", "origin", "git@github.com:ForkHorizon/Example.git")
	w.write("a b.txt", "x")
	w.git("add", ".")
	w.git("commit", "-q", "-m", "first")
	// Every Python gate logs its arguments and then does what the file named after it says.
	w.program("python3", `name=$(basename "$1" .py); echo "$*" >> "$W/python.log"; [ -f "$W/$name" ] && . "$W/$name"; exit 0`)
	api := httptest.NewServer(w)
	t.Cleanup(api.Close)
	t.Setenv("W", folder)
	t.Setenv("PATH", w.bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir()) // the settings also read the device file, which is the owner's
	t.Setenv("CI_SCOPE_URL", strings.Replace(api.URL, "127.0.0.1", "localhost", 1))
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "read-token")
	return w
}

// lanes sets the server config: the command of the tests, "" for none, and the code rules.
func (w *world) lanes(tests string, rules bool) {
	w.config = map[string]any{
		"schema": json.Number("1"), "version": json.Number("7"), "protectedFiles": []any{},
		"lanes": map[string]any{
			"code-rules": map[string]any{"enabled": rules, "params": map[string]any{
				"maxFileLines": json.Number("600"), "maxFunctionLines": json.Number("80"), "maxNestingDepth": json.Number("4"),
				"maxParameters": json.Number("5"), "ignore": []any{}, "forbidSuppressions": true,
			}},
			"agent-guard": map[string]any{"enabled": false},
			"language":    map[string]any{"enabled": false, "adapters": []any{}},
			"tests":       map[string]any{"enabled": tests != "", "command": tests},
		},
	}
}

func (w *world) ServeHTTP(reply http.ResponseWriter, request *http.Request) {
	w.mu.Lock()
	w.asked = append(w.asked, request.RequestURI)
	answer := w.answers[request.URL.Path]
	w.mu.Unlock()
	if answer != nil {
		answer(reply)
		return
	}
	switch request.URL.Path {
	case configRoute:
		text, err := server.Canonical(w.config)
		if err != nil {
			w.t.Error(err)
		}
		sum := sha256.Sum256([]byte(text))
		_, _ = fmt.Fprintf(reply, `{"config":%s,"digest":"%s"}`, text, hex.EncodeToString(sum[:]))
	case baselineRoute:
		_, _ = io.WriteString(reply, `{"baseline":{"files":[{"path":"Cargo.toml","fingerprint":"f1"}]},"approved":[{"path":"a","fingerprint":"f2"}]}`)
	case approvedRoute:
		_, _ = io.WriteString(reply, `{"approved":[{"path":"x_test.go","fingerprint":"f3"}]}`)
	}
}

func refusing(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { w.WriteHeader(status); _, _ = io.WriteString(w, body) }
}

func (w *world) requests() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string{}, w.asked...)
}

// allAsked says whether each of the three routes was asked: on a busy machine one is asked again before another comes.
func (w *world) allAsked() bool {
	asked := strings.Join(w.requests(), " ")
	return strings.Contains(asked, configRoute) && strings.Contains(asked, baselineRoute) && strings.Contains(asked, approvedRoute)
}

func (w *world) git(args ...string) string {
	w.t.Helper()
	command := exec.Command("git", append([]string{"-C", w.root}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// write writes a file of the project.
func (w *world) write(name, text string) {
	w.t.Helper()
	path := filepath.Join(w.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// gate says what a Python gate does, by the name of its script.
func (w *world) gate(name, script string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.folder, name), []byte(script), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// goGate says what a gate inside the process does.
func (w *world) goGate(id string, run func(in gate.Input) result.Result) {
	w.t.Helper()
	at := slices.IndexFunc(w.gates, func(registered gate.Gate) bool { return registered.ID() == id })
	w.gates[at] = fakeGate{id, run}
}

// program puts a script on the PATH. It ends when these tests have ended: one that started itself again and again once
// ran on for 18 hours after they were killed.
func (w *world) program(name, script string) {
	w.t.Helper()
	text := fmt.Sprintf("#!/bin/sh\nkill -0 %d 2>/dev/null || exit 97\n%s\n", os.Getpid(), script)
	if err := os.WriteFile(filepath.Join(w.bin, name), []byte(text), 0o700); err != nil {
		w.t.Fatal(err)
	}
}

// slowGit logs every git call of the run and does what the script says before it.
func (w *world) slowGit(script string) {
	w.t.Helper()
	w.program("git", `echo "$*" >> "$W/git.log"; `+script+"\n"+`exec "`+w.realGit+`" "$@"`)
}

// remove deletes a file beside the checkout, which may not exist.
func (w *world) remove(name string) {
	w.t.Helper()
	if err := os.RemoveAll(filepath.Join(w.folder, name)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) log(name string) string {
	text, _ := os.ReadFile(filepath.Join(w.folder, name))
	return string(text)
}

func (w *world) exists(name string) bool {
	_, err := os.Stat(filepath.Join(w.folder, name))
	return err == nil
}

// until waits for something that happens in another goroutine or process.
func (w *world) until(what string, happened func() bool) {
	w.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !happened(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			w.t.Errorf("never: %s", what)
			return
		}
	}
}

func (w *world) start(stdin io.Reader, args ...string) (code int, stdout, stderr string) {
	var out, errOut strings.Builder
	p := program{stdin: stdin, stdout: &out, stderr: &errOut, activity: &w.sent, gates: w.gates, copy: w.copy, hold: hold.Wait}
	code = p.main(context.Background(), append([]string{"--root", w.root}, args...))
	return code, out.String(), errOut.String()
}

// check runs `ci-scope check` in the project.
func (w *world) check(args ...string) (code int, stdout, stderr string) {
	return w.start(strings.NewReader(""), args...)
}

// want checks a whole answer of the program.
func (w *world) want(code int, stdout, stderr string, args ...string) {
	w.t.Helper()
	if gotCode, gotOut, gotErr := w.check(args...); gotCode != code || gotOut != stdout || gotErr != stderr {
		w.t.Errorf("%q: exit %d, stdout %q, stderr %q\nwant: exit %d, stdout %q, stderr %q", args, gotCode, gotOut, gotErr, code, stdout, stderr)
	}
}
