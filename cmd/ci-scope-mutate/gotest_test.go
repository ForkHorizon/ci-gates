// Tests what counts as caught: endless tests, a broken package, code that does not compile.
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAnEndlessMutantIsStoppedAndCaught(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		limit  time.Duration
		code   string
		caught []string
	}{
		// On a very busy machine the outer limit may come first.
		"go test ends it":       {8 * time.Second, "func TestLoop(t *testing.T) {\n\tfor {\n\t}\n}\n", []string{"example.com/weak::<package>", timedOut}},
		"go test cannot end it": {2 * time.Second, "func init() {\n\tfor {\n\t}\n}\n\nfunc TestNone(t *testing.T) {}\n", []string{timedOut}},
	} {
		dir := weak(t)
		write(t, filepath.Join(dir, "loop_test.go"), "package weak\n\nimport \"testing\"\n\n"+test.code)
		found, err := goTest(t.Context(), dir, test.limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(found.failed) != 1 || !slices.Contains(test.caught, found.failed[0]) {
			t.Errorf("%s: %q, want %q", name, found.failed, test.caught)
		}
	}
}

func TestGoThatDoesNotStartIsNoResult(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if found, err := goTest(t.Context(), missing, time.Minute); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%+v, %v", found, err)
	}
}

// A go that hangs before any test runs must not give a mutant a verdict.
func TestAGoTestThatNeverEndsIsAnError(t *testing.T) {
	usual := wholeLimit
	wholeLimit = time.Second
	defer func() { wholeLimit = usual }()
	bin := t.TempDir()
	write(t, filepath.Join(bin, "go"), "#!/bin/sh\nsleep 600 &\necho $$ $! > \"$0.pids\"\nwait\n")
	if err := os.Chmod(filepath.Join(bin, "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	found, err := goTest(t.Context(), weak(t), time.Second)
	if err == nil || !strings.Contains(err.Error(), "go test did not end within 3s") || len(found.failed) > 0 {
		t.Errorf("%+v, %v", found, err)
	}
	pids := strings.Fields(contents(t, bin)[filepath.Join(bin, "go.pids")])
	if len(pids) != 2 {
		t.Fatalf("the stand-in did not run: %q", pids)
	}
	for _, pid := range pids {
		number, err := strconv.Atoi(pid)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "end of "+pid, func() bool { return errors.Is(syscall.Kill(number, 0), syscall.ESRCH) })
	}
}

func TestAPackageThatFailsOutsideItsTestsIsCaught(t *testing.T) {
	t.Parallel()
	dir := weak(t)
	write(t, filepath.Join(dir, "init_test.go"), "package weak\n\nfunc init() { panic(\"broken\") }\n")
	found, err := goTest(t.Context(), dir, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, found.failed, "example.com/weak::<package>")
}

// Code vet refuses still runs: it is the tests that must notice.
func TestVetDoesNotCatchAMutant(t *testing.T) {
	t.Parallel()
	dir := weak(t)
	write(t, filepath.Join(dir, "vet.go"), "package weak\n\nfunc Odd(n int) bool { return n != 1 || n != 2 }\n")
	found, err := goTest(t.Context(), dir, time.Minute)
	if err != nil || len(found.failed) > 0 || found.passed == 0 {
		t.Errorf("%+v, %v", found, err)
	}
}

func TestCodeThatDoesNotCompileIsNoCatch(t *testing.T) {
	t.Parallel()
	broken := "package weak\n\nfunc broken() { unused := 1 }\n"
	for _, name := range []string{"broken.go", "broken_test.go"} {
		dir := weak(t)
		write(t, filepath.Join(dir, name), broken)
		found, err := goTest(t.Context(), dir, time.Minute)
		if err != nil || !found.notCompiled {
			t.Errorf("%s: %+v, %v", name, found, err)
		}
	}
	// The broken package itself has no tests; those of a folder under it do not import it.
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/top\n\ngo 1.26\n")
	write(t, filepath.Join(dir, "top.go"), "package top\n\nfunc broken() { unused := 1 }\n")
	write(t, filepath.Join(dir, "sub", "sub_test.go"), "package sub\n\nimport \"testing\"\n\nfunc TestSub(t *testing.T) {}\n")
	if found, err := goTest(t.Context(), dir, time.Minute); err != nil || !found.notCompiled {
		t.Errorf("no tests of its own: %+v, %v", found, err)
	}
}

// Compiling takes as long as the machine is busy: that is not the mutant's fault.
func TestOnlyTheTestBinaryIsTimed(t *testing.T) {
	t.Parallel()
	stopped := make(chan struct{}, 1)
	report := events{limit: 50 * time.Millisecond, stop: func() { stopped <- struct{}{} }}
	send := func(line string) {
		if _, err := report.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	quiet := func(when string) {
		select {
		case <-stopped:
			t.Error("stopped " + when)
		case <-time.After(200 * time.Millisecond):
		}
	}
	send(`{"Action":"build-output","ImportPath":"p"}`)
	quiet("while compiling")
	report.limit = time.Hour
	send(`{"Action":"start","Package":"p"}`)
	send(`{"Action":"pass","Package":"p","Test":"T","Elapsed":9}`)
	send(`{"Action":"pass","Package":"p","Elapsed":1.5}`)
	if report.timers["p"].Stop() {
		t.Error("the time of p goes on after its end")
	}
	report.limit = 50 * time.Millisecond
	send(`{"Action":"start","Package":"q"}`)
	select {
	case <-stopped:
	case <-time.After(time.Minute):
		t.Error("an endless test binary is not stopped")
	}
	if got := report.outcome().slowest; got != 1500*time.Millisecond {
		t.Errorf("slowest %s", got)
	}
}

func TestOnlyTestsCountAsPassed(t *testing.T) {
	var report events
	report.read([]byte(`{"Action":"skip","Package":"p","Test":"Skipped"}`))
	report.read([]byte(`{"Action":"pass","Package":"p"}`))
	if got := report.outcome(); got.passed != 0 || !slices.Equal(got.ran, []string{"p::Skipped"}) || green(got) == nil {
		t.Errorf("a package without a passed test: %+v", got)
	}
	report.read([]byte(`{"Action":"pass","Package":"p","Test":"T/sub"}`))
	report.read([]byte(`{"Action":"pass","Package":"p","Test":"T"}`))
	if got := report.outcome(); got.passed != 2 || !slices.Equal(got.ran, []string{"p::Skipped", "p::T"}) || green(got) != nil {
		t.Errorf("%+v", got)
	}
}

func TestStoppingGoStopsWhatItStarted(t *testing.T) {
	t.Parallel()
	dir := weak(t)
	write(t, filepath.Join(dir, "loop_test.go"), `package weak

import (
	"os"
	"strconv"
	"testing"
)

func TestLoop(t *testing.T) {
	if os.WriteFile("pid.tmp", []byte(strconv.Itoa(os.Getpid())), 0o644) != nil || os.Rename("pid.tmp", "pid") != nil {
		t.Fatal("no pid file")
	}
	for {
	}
}
`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	command := goCommand(ctx, dir, "test", "-timeout=10m", ".")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	var text []byte
	waitFor(t, "test binary", func() bool {
		var err error
		text, err = os.ReadFile(filepath.Join(dir, "pid"))
		return err == nil
	})
	pid, err := strconv.Atoi(string(text))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	cancel()
	_ = command.Wait()
	for deadline := time.Now().Add(20 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("test binary %d is still there", pid)
		}
	}
}
