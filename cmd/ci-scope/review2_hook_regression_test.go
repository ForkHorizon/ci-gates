// Regressions from hook review round 2: unwritable markers in either order, interrupts and deep nesting.
package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestUnwritableMarkerWaiterFirstThenStopShowsOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	f := newFakeHook(answerAlways(jobState("FAILED", 5)))
	code, text := waiterRun(t, f)
	if code != 2 || !strings.HasPrefix(text, "CI Scope: FAILED") {
		t.Fatalf("waiter: code=%d text=%q", code, text)
	}
	if again, _ := stopOnce(t, f); again != "" {
		t.Fatalf("stop showed it again: %q", again)
	}
}

func TestUnwritableMarkerWaiterLeavesOwnerRequest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	blockShownDir(t)
	if code, text := waiterRun(t, newFakeHook(answerAlways(jobState("NEEDS-OWNER", 5)))); code != 0 || text != "" {
		t.Fatalf("code=%d text=%q", code, text)
	}
}

func TestInterruptedWaiterStopsAtOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	previous := commandContext
	commandContext = ctx
	defer func() { commandContext = previous }()
	f := newFakeHook(func(time.Time, int) (verdict, error) { return verdict{}, errors.New("cancelled") })
	if code, _ := waiterRun(t, f); code != 0 || f.calls > 1 {
		t.Fatalf("code=%d polls=%d", code, f.calls)
	}
}

func TestDeeplyNestedSubstitutionIsBounded(t *testing.T) {
	for _, prefix := range []string{"$(", `"$(`} {
		command := strings.Repeat(prefix, 1<<18) + "git push"
		started := time.Now()
		got, _ := pushDirectories(command, "/work")
		if took := time.Since(started); took > 3*time.Second {
			t.Fatalf("%q nesting took %s (%v)", prefix, took, got)
		}
	}
	var out bytes.Buffer
	if code := runHook([]string{"pushed"}, strings.NewReader(`{"session_id":"s","tool_input":{"command":"`+strings.Repeat("$(", 1<<20)+`"}}`), &out, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
