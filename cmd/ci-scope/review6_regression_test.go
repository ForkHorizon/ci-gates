// Covers the sixth review's polling, output and restart coordination findings.
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWaitReadsSlowJobsAndOwnerRequests(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := waitPoller{
		clock:  func() time.Time { return now },
		target: target{repository: "owner/repo", head: testHead},
		jobs: func(budget time.Duration) (map[string]any, error) {
			now = now.Add(4 * time.Second)
			return map[string]any{"recent": []any{map[string]any{
				"repository": "owner/repo", "headSha": testHead, "status": "failed",
			}}}, nil
		},
		requests: func(_ map[string]any, budget time.Duration) ([]any, error) {
			if budget < 2*time.Second {
				t.Fatalf("owner request budget=%v", budget)
			}
			now = now.Add(2 * time.Second)
			return []any{}, nil
		},
	}
	v, _, err := p.poll(30 * time.Second)
	if err != nil || v.state != "FAILED" {
		t.Fatalf("verdict=%#v error=%v", v, err)
	}
}

func TestDoctorJSONIncludesContractFields(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	reportDoctor(&out, doctorReport{opts: options{json: true}, verdict: verdict{state: "PASSED"}})
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"job", "sinceProgressMs", "stallMs", "ownerRequests"} {
		if _, ok := payload[field]; !ok {
			t.Fatalf("missing %s in %s", field, out.String())
		}
	}
}

func TestRestartLockRecognizesLegacyMonotonicMarker(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "Library/Caches/CI-Scope/agent-restart.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("12345.000000000"), 0600); err != nil {
		t.Fatal(err)
	}
	f, refusal := lockRestart()
	if f != nil {
		unlockRestart(f)
		t.Fatal("recent legacy restart was allowed")
	}
	if refusal == "" {
		t.Fatal("missing refusal")
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	f, refusal = lockRestart()
	if f == nil || refusal != "" {
		t.Fatalf("expired legacy marker blocked restart: %s", refusal)
	}
	unlockRestart(f)
}
