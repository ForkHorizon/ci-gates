// Tests cases identified during the fourth independent review.
package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWaitAllowsRecoveryAtEachOutageBoundary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	start := time.Unix(1_800_000_000, 0)
	now := start
	poll := func(time.Duration) (verdict, map[string]any, error) {
		elapsed := now.Sub(start)
		switch {
		case elapsed < 60*time.Second, elapsed > 60*time.Second && elapsed < 123*time.Second:
			return verdict{}, nil, context.DeadlineExceeded
		case elapsed == 60*time.Second:
			return verdict{state: "RUNNING"}, nil, nil
		default:
			return verdict{state: "PASSED"}, nil, nil
		}
	}
	var out bytes.Buffer
	code := waitLoop(options{timeout: 180, json: true}, target{}, &out, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll:  poll, restart: func(context.Context) {},
	})
	if code != 0 {
		t.Fatalf("exit=%d elapsed=%v output=%q", code, now.Sub(start), out.String())
	}
}

func TestWaitGraceUsesCommandStart(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	now := start.Add(time.Second)
	var out bytes.Buffer
	code := waitLoop(options{timeout: 90, waitStarted: start, json: true}, target{}, &out, waitServices{
		clock: waitClock{now: func() time.Time { return now }, sleep: func(d time.Duration) { now = now.Add(d) }},
		poll: func(time.Duration) (verdict, map[string]any, error) {
			return verdict{state: "NOT-TRACKED"}, nil, nil
		}, restart: func(context.Context) {},
	})
	if code != 5 || now.Sub(start) != 90*time.Second {
		t.Fatalf("exit=%d elapsed=%v output=%q", code, now.Sub(start), out.String())
	}
}

func TestCancelCompletedRunningJobReportsRequest(t *testing.T) {
	before := []map[string]any{{"id": "job", "status": "running", "attempts": 1.0}}
	reply := map[string]any{"recent": []any{map[string]any{
		"id": "job", "repository": "owner/repo", "headSha": testHead,
		"status": "cancelled", "attempts": 1.0, "report": map[string]any{},
	}}}
	v := cancelOutcome(target{repository: "owner/repo", head: testHead}, server{},
		map[string]any{"cancelled": 1.0, "matched": 1.0}, reply, before)
	if v.state != "RUNNING" || v.detail != "cancel requested for "+testHead[:7] {
		t.Fatalf("verdict=%#v", v)
	}
}

func TestTargetExpandsHomeAndAcceptsOriginAlias(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "checkout")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init"}, {"remote", "add", "origin", "https://git.company.test/Owner/Repo.git"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "test"},
	} {
		if _, err := git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	got, err := resolveTarget(options{root: "~/checkout"})
	canonical, canonicalErr := filepath.EvalSymlinks(dir)
	if err != nil || canonicalErr != nil || got.root != canonical || got.repository != "Owner/Repo" {
		t.Fatalf("target=%#v error=%v", got, err)
	}
}
