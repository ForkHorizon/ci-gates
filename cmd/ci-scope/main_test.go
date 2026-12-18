// Tests the process entry point: an interrupt ends a wait.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// testHead is the commit the tests of this package ask about; internal/core's tests declare the same value.
const testHead = "0123456789abcdef0123456789abcdef01234567"

func TestInterruptWaitProcess(t *testing.T) {
	if os.Getenv("CI_SCOPE_TEST_INTERRUPT_HELPER") == "1" {
		os.Args = []string{"ci-scope", "wait", "--repository", "owner/repo", "--head", testHead, "--json"}
		main()
		return
	}
	started := make(chan struct{}, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { started <- struct{}{}; <-r.Context().Done() }))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInterruptWaitProcess$")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "CI_SCOPE_TEST_INTERRUPT_HELPER=1", "CI_SCOPE_URL="+strings.Replace(ts.URL, "127.0.0.1", "localhost", 1), "CI_SCOPE_CONFIG_TOKEN=test-read-token")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("wait did not request jobs")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	if err == nil || cmd.ProcessState.ExitCode() != 130 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "interrupted") {
		t.Fatalf("err=%v output=%q", err, out.String())
	}
}
