// Tests the hook entry points end to end: stdin JSON, a temporary HOME, a local HTTP server and real git.
package hook

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// liveHome points HOME at a temporary folder whose device.json names url; it returns the request counter.
func liveHome(t *testing.T, handler http.HandlerFunc) *atomic.Int32 {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CI_SCOPE_URL", "")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "")
	hits := &atomic.Int32{}
	url := "http://localhost:1"
	if handler != nil {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); handler(w, r) }))
		t.Cleanup(ts.Close)
		url = strings.Replace(ts.URL, "127.0.0.1", "localhost", 1)
	}
	dir := filepath.Join(home, ".config/ci-scope")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device.json"), []byte(fmt.Sprintf(`{"url":%q,"token":"read-token"}`, url)), 0600); err != nil {
		t.Fatal(err)
	}
	return hits
}

func hookRun(args []string, stdin string) (int, string, string, time.Duration) {
	var out, errOut bytes.Buffer
	started := time.Now()
	code := RunHook(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String(), time.Since(started)
}

func TestStopWithoutSessionFileIsFastAndOffline(t *testing.T) {
	hits := liveHome(t, func(http.ResponseWriter, *http.Request) {})
	code, out, _, took := hookRun([]string{"stop"}, `{"session_id":"none","cwd":"/x","stop_hook_active":false}`)
	if code != 0 || out != "" || hits.Load() != 0 || took > 2*time.Second {
		t.Fatalf("code=%d out=%q hits=%d took=%s", code, out, hits.Load(), took)
	}
}

func TestStopMalformedAndMissingFieldsLetTurnEnd(t *testing.T) {
	liveHome(t, func(w http.ResponseWriter, _ *http.Request) { // a server that would block a valid stop
		_, _ = fmt.Fprintf(w, `{"recent":[{"id":"j","repository":"owner/repo","headSha":%q,"status":"running","updatedAt":1}],"agentSeenAt":%d}`, testHead, time.Now().UnixMilli())
	})
	sessionWith(t, sid, repoTarget("/r", time.Now()))
	if _, out, _, _ := hookRun([]string{"stop", "--agent", "codex"}, `{"session_id":"`+sid+`"}`); !strings.Contains(out, "still running") {
		t.Fatalf("the valid input does not block: %q", out)
	}
	for _, stdin := range []string{"", "not json", "[]", `{"session_id":"../../etc/passwd"}`, `{"cwd":"/x"}`} {
		if code, out, _, _ := hookRun([]string{"stop", "--agent", "codex"}, stdin); code != 0 || out != "" {
			t.Fatalf("%q: code=%d out=%q", stdin, code, out)
		}
	}
}

func TestStopServerUnreachableNeverBlocks(t *testing.T) {
	liveHome(t, nil) // http://localhost:1 refuses connections
	sessionWith(t, sid, repoTarget("/r", time.Now()))
	code, out, _, took := hookRun([]string{"stop"}, `{"session_id":"`+sid+`"}`)
	if code != 0 || out != "" || took > 4*time.Second {
		t.Fatalf("code=%d out=%q took=%s", code, out, took)
	}
}

func TestStopBudgetWithThreeTargetsAndSlowServer(t *testing.T) {
	liveHome(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(10 * time.Second):
		case <-r.Context().Done():
		}
	})
	targets := []sessionTarget{}
	for _, name := range []string{"a", "b", "c"} {
		st := repoTarget("/r/"+name, time.Now())
		st.Repository = "owner/" + name
		targets = append(targets, st)
	}
	sessionWith(t, sid, targets...)
	if stopBudget+stopLockWait > 3*time.Second {
		t.Errorf("the budgets add up to %s, the Stop hook has 3s", stopBudget+stopLockWait)
	}
	code, out, _, took := hookRun([]string{"stop"}, `{"session_id":"`+sid+`","stop_hook_active":true}`)
	// Twice the 3 s, as a slow machine needs time of its own. Without a deadline three targets in a row take 7.5 s and
	// a server that is waited for takes 10 s.
	if code != 0 || out != "" || took > 6*time.Second || len(readSession(sid)) != 3 {
		t.Fatalf("code=%d out=%q took=%s targets=%d", code, out, took, len(readSession(sid)))
	}
}

func TestStopIgnoresStopHookActiveAndReadsLiveServer(t *testing.T) {
	liveHome(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"recent":[{"id":"j","repository":"owner/repo","headSha":%q,"status":"running","updatedAt":1}],"agentSeenAt":%d}`, testHead, time.Now().UnixMilli())
	})
	sessionWith(t, sid, repoTarget("/r", time.Now()))
	_, out, _, _ := hookRun([]string{"stop"}, `{"session_id":"`+sid+`","stop_hook_active":true}`)
	if !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "still running") {
		t.Fatalf("out=%q", out)
	}
}

func TestStopTargetRepositoryDeletedIsDropped(t *testing.T) {
	liveHome(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"recent":[]}`) })
	gone := filepath.Join(t.TempDir(), "gone")
	sessionWith(t, sid, repoTarget(gone, time.Now()))
	code, out, _, _ := hookRun([]string{"stop"}, `{"session_id":"`+sid+`"}`)
	if code != 0 || out != "" || len(readSession(sid)) != 0 {
		t.Fatalf("code=%d out=%q session=%+v", code, out, readSession(sid))
	}
}

func TestNoSessionPushedNothingIsNeverBlockedEvenWithOldVerdict(t *testing.T) {
	hits := liveHome(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"recent":[{"id":"j","repository":"owner/repo","headSha":%q,"status":"failed","updatedAt":1}]}`, testHead)
	})
	sessionWith(t, "other-session", repoTarget("/r", time.Now()))
	if _, out, _, _ := hookRun([]string{"stop"}, `{"session_id":"`+sid+`"}`); out != "" || hits.Load() != 0 {
		t.Fatalf("out=%q hits=%d", out, hits.Load())
	}
}

func TestHookUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}, {"stop", "--agent", "gpt"}, {"stop", "--record-only"}, {"pushed", "extra"}} {
		if code, _, errOut, _ := hookRun(args, "{}"); code != 1 || !strings.Contains(errOut, "usage") {
			t.Fatalf("%v: code=%d", args, code)
		}
	}
}
