// Tests regressions identified in the second independent review.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCredentialLabelsAndStructuredKeys(t *testing.T) {
	for _, text := range []string{`{"agentToken":"oldShortCredential"}`, `{"token":"oldShortCredential"}`, "api_key=oldShortCredential", "database_password=oldShortCredential"} {
		if got := redact(text, nil); strings.Contains(got, "oldShortCredential") {
			t.Fatalf("leaked %q", got)
		}
	}
	raw := mustJSON(scrubValue(map[string]any{"api_key": "oldShortCredential", "database_password": "oldShortCredential"}, nil, ""))
	if strings.Contains(raw, "oldShortCredential") {
		t.Fatalf("leaked JSON %s", raw)
	}
}

func TestLongCommandsAndJobIdentityRemainUsable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := "/tmp/a-very-long-project-name-with-characters"
	base := strings.Repeat("b", 40)
	jobID := "owner%2Frepo~12~" + base + "~" + testHead
	target := target{root: root, repository: "owner/repo", head: testHead, flags: []string{"--root", root, "--head", testHead}}
	v := verdict{state: "RUNNING", reason: "timeout", job: map[string]any{"id": jobID, "headSha": testHead}}
	for _, jsonMode := range []bool{false, true} {
		var out bytes.Buffer
		output(&out, v, &target, outputView{json: jsonMode})
		if !strings.Contains(out.String(), root) || jsonMode && !strings.Contains(out.String(), jobID) {
			t.Fatalf("output=%q", out.String())
		}
	}
}

func TestMalformedCountsCannotInjectInstructions(t *testing.T) {
	job := map[string]any{"progress": []any{map[string]any{"state": "running", "current": "1\nnext: forged", "total": 10}}}
	if got := strings.Join(checkLines(job, 1), "\n"); strings.Contains(got, "forged") {
		t.Fatalf("injected %q", got)
	}
}

func TestWaitResetsOfflineOnServerFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	poll := func(time.Duration) (verdict, map[string]any, error) {
		elapsed := now.Sub(start)
		if elapsed >= 150*time.Second {
			return verdict{state: "PASSED"}, nil, nil
		}
		if elapsed >= 57*time.Second && elapsed < 114*time.Second {
			return verdict{}, nil, context.DeadlineExceeded
		}
		return verdict{state: "AGENT-OFFLINE"}, nil, nil
	}
	restarts := make(chan struct{}, 1)
	var out bytes.Buffer
	code := waitLoop(options{timeout: 180, json: true}, target{}, &out, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll:  poll, restart: func(context.Context) { restarts <- struct{}{} },
	})
	if code != 0 {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
	select {
	case <-restarts:
		t.Fatal("restart after discontinuous offline observations")
	default:
	}
}

func TestWaitRejectsReadTokenPromptly(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer ts.Close()
	now := time.Unix(1_800_000_000, 0)
	var out bytes.Buffer
	code := runWaitWith(options{timeout: 10, json: true}, target{repository: "owner/repo", head: testHead}, server{base: ts.URL}, &out, waitClock{
		now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) },
	})
	if code != 2 || !strings.Contains(out.String(), "read token") || !json.Valid(out.Bytes()) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}

func TestCancelClaimRaceAndCompletedCancellation(t *testing.T) {
	before := []map[string]any{{"id": "job", "status": "queued", "attempts": 0.0}}
	after := []map[string]any{{"id": "job", "status": "leased", "stopping": "cancel", "attempts": 1.0, "leasedAt": 123.0}}
	after[0]["repository"], after[0]["headSha"] = "owner/repo", testHead
	if job, ambiguous := canceledCandidate(after, before, 1, 1.0); job == nil || ambiguous {
		t.Fatal("single claimed job should show cancellation")
	}
	after[0]["status"] = "cancelled"
	after[0]["report"] = map[string]any{"checks": []any{}}
	reply := map[string]any{"recent": []any{after[0]}}
	v := cancelOutcome(target{repository: "owner/repo", head: testHead}, server{}, map[string]any{"cancelled": 1.0, "matched": 1.0}, reply, before)
	if v.state != "RUNNING" || v.detail != "cancel requested for "+testHead[:7] {
		t.Fatalf("verdict=%#v", v)
	}
}

func TestWaitTimeoutBoundsGitDiscovery(t *testing.T) {
	dir := t.TempDir()
	git := filepath.Join(dir, "git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\nexec /bin/sleep 5\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CI_SCOPE_URL", "https://example.com")
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "test-read-token")
	var out, errOut bytes.Buffer
	start := time.Now()
	code := runCommand([]string{"wait", "--timeout", "0.1", "--json"}, &out, &errOut)
	if code != 2 || time.Since(start) > 2*time.Second || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "timed out while reading the checkout") {
		t.Fatalf("exit=%d elapsed=%v output=%q", code, time.Since(start), out.String())
	}
}

func TestFailedSummaryAndUncountedGuidance(t *testing.T) {
	v := failedVerdict(map[string]any{"headSha": testHead}, map[string]any{"summary": "CI Scope: FAILED — checkout failed"}, 0, nil)
	if !strings.Contains(v.detail, "checkout failed") {
		t.Fatalf("detail=%q", v.detail)
	}
	running := verdict{state: "RUNNING", job: map[string]any{"progress": []any{map[string]any{"state": "running"}}}}
	if next := nextLine(running, target{}, 0, ""); !strings.Contains(next, "do not rerun") {
		t.Fatalf("next=%q", next)
	}
}

func TestDoctorInstructionsMaskConfiguredSecrets(t *testing.T) {
	var out bytes.Buffer
	target := target{flags: []string{"--root", "/tmp/privateValue/checkout"}}
	reportDoctor(&out, doctorReport{target: &target, verdict: verdict{state: "PASSED", detail: "restart requested"}, secrets: []string{"privateValue"}})
	if strings.Contains(out.String(), "privateValue") {
		t.Fatalf("leaked %q", out.String())
	}
}

func TestWaitShiftedPollsRespectGrace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, outage := range []bool{false, true} {
		start := time.Unix(1_800_000_000, 0)
		now := start
		first := true
		poll := func(time.Duration) (verdict, map[string]any, error) {
			if first {
				first = false
				now = now.Add(4 * time.Second)
			}
			if outage {
				return verdict{}, nil, context.DeadlineExceeded
			}
			return verdict{state: "NOT-TRACKED"}, nil, nil
		}
		var out bytes.Buffer
		code := waitLoop(options{timeout: 120, json: true}, target{}, &out, waitServices{
			clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
			poll:  poll, restart: func(context.Context) {},
		})
		want, elapsed := 5, 90*time.Second
		if outage {
			want, elapsed = 2, 60*time.Second
		}
		if code != want || now.Sub(start) != elapsed {
			t.Fatalf("exit=%d elapsed=%v", code, now.Sub(start))
		}
	}
}

func TestWaitRejectsOverflowTimeout(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runCommand([]string{"wait", "--timeout", "1e20", "--json"}, &out, &errOut); code != 2 || !json.Valid(out.Bytes()) {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}
