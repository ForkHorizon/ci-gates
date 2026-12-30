// --start-on-stdin: the server is asked at once and the checkout is left alone until "go". And a stop by a signal.
package run

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/hold"
)

var agentFlags = []string{"--start-on-stdin", "--repository", "a/b", "--event", "pull_request", "--base", "b1", "--head", "h1"}

type answer struct {
	code           int
	stdout, stderr string
}

func TestTheRootIsNotTouchedBeforeGo(t *testing.T) {
	w := newWorld(t)
	w.slowGit("")
	root := w.root
	if err := os.Rename(root, root+"-later"); err != nil { // the agent has not cloned it yet
		t.Fatal(err)
	}
	// A checkout that is half done has a file which the finished one has not.
	w.write(".github/workflows/early.yml", "")
	stdin, agent := io.Pipe()
	done := make(chan answer, 1)
	go func() {
		code, stdout, stderr := w.start(stdin, agentFlags...)
		done <- answer{code, stdout, stderr}
	}()
	w.until("the three requests", w.allAsked)
	time.Sleep(200 * time.Millisecond) // for a run that does not wait
	if w.exists("git.log") || w.exists("python.log") || len(done) != 0 {
		t.Errorf("before go: git %q, gates %q, ended %d", w.log("git.log"), w.log("python.log"), len(done))
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+"-later", root); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.WriteString(agent, "go\n") }() // stays open: nothing after the line is waited for
	if got := <-done; got != (answer{0, "CI Scope: PASSED — 6 of 6 checks passed\n", ""}) {
		t.Errorf("%+v", got)
	}
	if !strings.Contains(w.log("git.log"), "ls-files") {
		t.Errorf("git calls after go: %q", w.log("git.log"))
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(into []byte) (int, error) { return f(into) }

func TestAnythingButGoStopsTheRun(t *testing.T) {
	for _, input := range []string{"", "go", "\n", "no\n", "go \n", " go\n", "GO\n", "go\r\n", strings.Repeat("x", 100_000)} {
		w := newWorld(t)
		w.slowGit("")
		w.answers[configRoute] = refusing(503, "") // it would be asked again after 2 s
		// Only once the three requests are there: one that is still on its way would look like a new one.
		stdin := io.MultiReader(readerFunc(func([]byte) (int, error) {
			w.until("the three requests", w.allAsked)
			return 0, io.EOF
		}), strings.NewReader(input))
		code, stdout, stderr := w.start(stdin, append(agentFlags, "--hook")...)
		if code != 2 || stdout != failed+"stopped before the checkout was ready\n" || stderr != "" {
			t.Errorf("%.9q: exit %d, stdout %q, stderr %q", input, code, stdout, stderr)
		}
		asked := len(w.requests())
		time.Sleep(20 * time.Millisecond)
		if w.exists("git.log") || w.exists("python.log") || len(w.requests()) != asked {
			t.Errorf("%.9q: git %q, gates %q, requests %d and then %q", input, w.log("git.log"), w.log("python.log"), asked, w.requests())
		}
	}
}

func TestAStoppedRunDoesNotWaitForTheServer(t *testing.T) {
	w := newWorld(t)
	w.answers[configRoute] = refusing(503, "")
	stdin, agent := io.Pipe()
	ended := make(chan time.Time, 1)
	go func() {
		w.start(stdin, agentFlags...)
		ended <- time.Now()
	}()
	w.until("the config is asked", w.allAsked)
	closed := time.Now()
	_ = agent.Close()
	if took := (<-ended).Sub(closed); took > 4*time.Second { // the retries take 7 s
		t.Errorf("it went on for %s", took)
	}
}

func TestStartOnStdinNeedsTheRepository(t *testing.T) {
	w := newWorld(t)
	w.slowGit("")
	w.want(2, failed+"--start-on-stdin needs --repository\n", "", "--start-on-stdin")
	w.want(2, "", usage+"ci-scope check: error: unrecognized arguments: --start\n", "--start")
	if w.exists("git.log") || len(w.requests()) != 0 {
		t.Errorf("git %q, requests %q", w.log("git.log"), w.requests())
	}
}

// Ctrl-C reaches git as well as the run, which may notice it later: here half a second after git is gone.
func TestASignalThatAlsoEndsGitIsNoFailureOfTheRun(t *testing.T) {
	w := newWorld(t)
	w.slowGit(`case "$*" in *ls-files*) run=$PPID; (sleep 0.5; kill -TERM $run) >/dev/null 2>&1 & kill -TERM $$;; esac`)
	run := exec.Command(os.Args[0])
	run.Env = append(os.Environ(), stopHelper+"="+w.folder)
	if output, _ := run.CombinedOutput(); run.ProcessState.ExitCode() != 128+15 || len(output) != 0 {
		t.Errorf("exit %d, output %q", run.ProcessState.ExitCode(), output)
	}
}

const stopHelper = "CI_SCOPE_RUN_STOP_TEST"

// stopped is the process that TestASignal stops: a whole run in the world of the test.
func stopped(folder string) {
	command.StopOnSignal()
	os.Exit(program{
		stdin: strings.NewReader(""), stdout: os.Stdout, stderr: os.Stderr, hold: hold.Wait, copy: folder + "/gates",
		gates: append(gate.Registry{passing("protected-files"), passing("test-protection")}, gates...),
	}.main(context.Background(), []string{"--root", folder + "/project"}))
}

func TestASignalKillsEveryCommandAndRemovesTheFolderOfTheRun(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		w := newWorld(t)
		const hang = `name=$(basename "$0"); echo $$ > "$W/$name.pid.part"; mv "$W/$name.pid.part" "$W/$name.pid"; sleep 60`
		w.lanes("", false)
		w.config["lanes"].(map[string]any)["language"] = map[string]any{"enabled": true, "adapters": []any{"python", "web"}}
		w.program("ruff", hang)
		w.program("node", hang)
		temporary := w.folder + "/tmp"
		if err := os.Mkdir(temporary, 0o700); err != nil {
			t.Fatal(err)
		}
		run := exec.Command(os.Args[0])
		run.Env = append(os.Environ(), stopHelper+"="+w.folder, "TMPDIR="+temporary)
		var out strings.Builder
		run.Stdout, run.Stderr = &out, &out
		if err := run.Start(); err != nil {
			t.Fatal(err)
		}
		var groups []int
		for _, name := range []string{"ruff", "node"} {
			w.until(name+" runs", func() bool { return w.exists(name + ".pid") })
			id, err := strconv.Atoi(strings.TrimSpace(w.log(name + ".pid")))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-id, syscall.SIGKILL) })
			groups = append(groups, id)
		}
		if made, _ := filepath.Glob(temporary + "/ci-scope-config-*"); len(made) != 1 {
			t.Errorf("the run has the folders %q", made)
		}
		if err := run.Process.Signal(signal); err != nil {
			t.Fatal(err)
		}
		if _ = run.Wait(); run.ProcessState.ExitCode() != 128+int(signal) || out.String() != "" {
			t.Errorf("%s: exit %d, output %q", signal, run.ProcessState.ExitCode(), out.String())
		}
		for _, id := range groups {
			w.until("the command is gone", func() bool { return syscall.Kill(-id, 0) != nil })
		}
		if left, _ := filepath.Glob(temporary + "/ci-scope-config-*"); len(left) != 0 {
			t.Errorf("%s left %q", signal, left)
		}
	}
}
