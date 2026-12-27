// Tests that a stopped process takes its running commands with it. Each test starts this test binary again as the
// process to stop; see TestMain.
package command

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const helperEnv = "CI_SCOPE_COMMAND_TEST"

func TestMain(m *testing.M) {
	if name := os.Getenv(helperEnv); name != "" {
		_ = os.Unsetenv(helperEnv)
		helpers[name](os.Args[1:])
		os.Exit(1) // a helper that is not stopped
	}
	os.Exit(m.Run())
}

var helpers = map[string]func(args []string){
	// exits tells when it exits.
	"exits": func([]string) {
		time.Sleep(10 * time.Millisecond)
		fmt.Println(time.Now().UnixNano())
		os.Exit(0)
	},
	// storm keeps starting commands until it is stopped.
	"storm": func(args []string) {
		StopOnSignal()
		for range 20 {
			go func() {
				Run(context.Background(), Spec{Argv: []string{"/bin/sh", "-c", `echo $$ >> "$0"; for n in 1 2 3 4 5 6 7 8 9; do sleep 60 & sleep 60 & done; wait`, args[0]}})
				os.Exit(1)
			}()
		}
		time.Sleep(time.Minute)
	},
	// failing is stopped while its commands fail to start: it must not go on to the next one for ever.
	"failing": func([]string) {
		StopOnSignal()
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		for start := time.Now(); time.Since(start) < 20*time.Second; {
			Run(context.Background(), Spec{Argv: []string{"definitely-not-a-program-xyz"}})
		}
	},
	// unheard has a command that reports progress to a stderr nobody reads any more.
	"unheard": func([]string) {
		_, _ = io.Copy(io.Discard, os.Stdin) // until the other end of stderr is closed
		spec := shell("echo '::ci-scope-progress::{\"step\":\"x\"}'; sleep 0.2; echo done")
		spec.Activity = Listener()
		got := Run(context.Background(), spec)
		fmt.Print(got.Ended, " ", strings.HasSuffix(got.Output, "done\n"))
		os.Exit(0)
	},
}

func helper(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	cmd.Env = append(os.Environ(), helperEnv+"="+name, "GORACE=atexit_sleep_ms=0") // -race waits 1 s at every exit
	return cmd
}

func exitOf(err error) int {
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		return failed.ExitCode()
	}
	return 0
}

func TestAStopWhileCommandsStartLeavesNone(t *testing.T) {
	t.Parallel()
	for round := range 5 {
		list := filepath.Join(t.TempDir(), "processes")
		processes := func() (ids []int) {
			data, _ := os.ReadFile(list)
			for word := range strings.FieldsSeq(string(data)) {
				id, _ := strconv.Atoi(word)
				ids = append(ids, id)
			}
			return ids
		}
		cmd := helper(t, "storm", list)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		eventually(t, "commands run", func() bool { return len(processes()) > round*4 })
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if code := exitOf(cmd.Wait()); code != 128+15 {
			t.Errorf("exit %d", code)
		}
		time.Sleep(200 * time.Millisecond) // a command that escaped writes its number by now
		for _, id := range processes() {
			t.Cleanup(func() { _ = kill(id) })
			eventually(t, "every command is gone", func() bool { return gone(-id) })
		}
	}
}

func TestAStopWhileACommandFailsToStart(t *testing.T) {
	t.Parallel()
	if code := exitOf(helper(t, "failing").Run()); code != 128+15 {
		t.Errorf("exit %d", code)
	}
}

func TestTheRunGoesOnWhenTheListenerIsGone(t *testing.T) {
	t.Parallel()
	cmd := helper(t, "unheard")
	cmd.Env = append(cmd.Env, "CI_SCOPE_ACTIVITY=1")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, writer
	start, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for _, end := range []io.Closer{writer, reader, start} {
		if err := end.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.Wait(); err != nil || out.String() != "ok true" {
		t.Errorf("%v, %q", err, out.String())
	}
}

func TestACommandIsRegisteredInItsOwnSessionWhileItRuns(t *testing.T) {
	t.Parallel()
	registered := func(id int) bool {
		running.mu.Lock()
		defer running.mu.Unlock()
		return running.ids[id]
	}
	id, seen := 0, t.TempDir()+"/seen"
	script := `import os, sys, time
print(os.getpid(), os.getsid(0), os.getpgid(0), flush=True)
while not os.path.exists(sys.argv[1]): time.sleep(0.01)`
	spec := Spec{Argv: []string{"python3", "-c", script, seen}}
	spec.Line = func(text string) *Event {
		id, _ = strconv.Atoi(strings.Fields(text)[0])
		if !registered(id) {
			t.Error("a running command is not registered")
		}
		if err := os.WriteFile(seen, nil, 0o600); err != nil {
			t.Error(err)
		}
		return nil
	}
	expect(t, Run(t.Context(), spec), 0, OK, fmt.Sprintf("%d %d %d\n", id, id, id))
	if registered(id) {
		t.Error("a finished command is still registered")
	}
}

// TestTheEndIsNoticedAtOnce is not parallel, so little else runs beside it. On a busy machine the end of a process
// reaches nobody quickly: a round also counts when os/exec alone needs as long, or, when os/exec alone misses the limit
// too, when half of the ends are noticed within it of os/exec. A poll never gets a good round: it is late every time.
func TestTheEndIsNoticedAtOnce(t *testing.T) {
	const runs, limit, rounds = 50, 5 * time.Millisecond, 5
	measure := func(run func(cmd *exec.Cmd) (string, time.Time)) (p50, p95 time.Duration) {
		var delays []time.Duration
		for range runs {
			text, noticed := run(helper(t, "exits"))
			exited, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			delays = append(delays, noticed.Sub(time.Unix(0, exited)))
		}
		return percentile(delays, 50), percentile(delays, 95)
	}
	for range rounds {
		p50, p95 := measure(func(cmd *exec.Cmd) (string, time.Time) {
			got := Run(t.Context(), Spec{Argv: cmd.Args, Env: cmd.Env})
			return got.Output, got.Finished
		})
		bareP50, bare := measure(func(cmd *exec.Cmd) (string, time.Time) {
			out, _ := cmd.StdoutPipe()
			_ = cmd.Start()
			text, _ := bufio.NewReader(out).ReadString('\n')
			_ = cmd.Wait()
			return text, time.Now()
		})
		t.Logf("end noticed after p50 %v, p95 %v; os/exec alone p50 %v, p95 %v", p50, p95, bareP50, bare)
		if p95 < bare+limit || bare > limit && p50 < bareP50+limit {
			return
		}
	}
	t.Errorf("no round of %d had p95 under %v", rounds, limit)
}
