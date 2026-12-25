// Tests that a stopped process takes its running commands with it. Each test starts this test binary again as the
// process to stop; see TestMain.
package command

import (
	"bufio"
	"context"
	"errors"
	"fmt"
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
		for range 40 {
			go func() {
				Run(context.Background(), Spec{Argv: []string{"/bin/sh", "-c", `echo $$ >> "$0"; exec sleep 60`, args[0]}})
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
	// full can write files of 1000 bytes only.
	"full": func([]string) {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 1000, Max: 1000}); err != nil {
			panic(err)
		}
		got := Run(context.Background(), shell("head -c 5000 /dev/zero; sleep 60"))
		fmt.Print(got.Finished.Sub(got.Started) < 50*time.Second, " ", got.Code, " ", got.Ended, " ", got.Output)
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
			eventually(t, "every command is gone", func() bool { return gone(id) })
		}
	}
}

func TestAStopWhileACommandFailsToStart(t *testing.T) {
	t.Parallel()
	if code := exitOf(helper(t, "failing").Run()); code != 128+15 {
		t.Errorf("exit %d", code)
	}
}

func TestAnOutputThatCannotBeKeptIsNoPass(t *testing.T) {
	t.Parallel()
	got, err := helper(t, "full").Output()
	if want := "true 127 failed cannot keep the output of head: write "; err != nil || !strings.HasPrefix(string(got), want) || !strings.HasSuffix(string(got), "file too large") {
		t.Errorf("%q, %v", got, err)
	}
}

func TestACommandIsRegisteredInItsOwnSessionWhileItRuns(t *testing.T) {
	t.Parallel()
	registered := func(id int) bool {
		running.mu.Lock()
		defer running.mu.Unlock()
		return running.ids[id]
	}
	id := 0
	spec := Spec{Argv: []string{"python3", "-c", "import os; print(os.getpid(), flush=True); print(os.getsid(0), os.getpgid(0))"}}
	spec.Line = func(text string) *Event {
		if id == 0 {
			id, _ = strconv.Atoi(text)
			for deadline := time.Now().Add(10 * time.Second); !registered(id); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) { // Start may still be about to register it
					t.Error("a running command is not registered")
					break
				}
			}
		}
		return nil
	}
	expect(t, Run(t.Context(), spec), 0, OK, fmt.Sprintf("%d\n%d %d\n", id, id, id))
	if registered(id) {
		t.Error("a finished command is still registered")
	}
}

// TestTheEndIsNoticedAtOnce is not parallel, so little else runs beside it. On a busy machine the end of a process
// reaches nobody quickly: a round also counts when os/exec alone needs as long, and a poll never gets a good round.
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
		_, bare := measure(func(cmd *exec.Cmd) (string, time.Time) {
			out, _ := cmd.StdoutPipe()
			_ = cmd.Start()
			text, _ := bufio.NewReader(out).ReadString('\n')
			_ = cmd.Wait()
			return text, time.Now()
		})
		t.Logf("end noticed after p50 %v, p95 %v; os/exec alone p95 %v", p50, p95, bare)
		if p95 < limit || p95 < bare+limit {
			return
		}
	}
	t.Errorf("no round of %d had p95 under %v", rounds, limit)
}
