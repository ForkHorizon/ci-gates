// Tests pushes run in the background: kept until they land, and the Stop hook waits for them.
package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestBackgroundPushIsNotDroppedBeforeItLands(t *testing.T) {
	for _, input := range []hookInput{pushedInput("git push &", ""), {sessionID: sid, toolName: "Bash", command: "git push", background: true}} {
		t.Setenv("HOME", t.TempDir())
		root, _ := pushedRepo(t, t.TempDir(), false)
		input.cwd = root
		f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
		f.isPushed = false // the push is still running when the hook starts
		start := f.now()
		if code := runHookPushed("claude", false, input, f.env(), &bytes.Buffer{}); code != 0 || f.now().Sub(start) < notTrackedGrace {
			t.Fatalf("%+v: code=%d waited %s", input, code, f.now().Sub(start))
		}
	}
	if in, _ := parseHookInput([]byte(`{"tool_input":{"command":"git push","run_in_background":true}}`)); !in.background {
		t.Fatal("run_in_background not read")
	}
}

func TestStopBlocksForBackgroundPushNotYetOnRemote(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFakeHook(answerAlways(core.Verdict{State: "NOT-TRACKED"}))
	f.isPushed = false // the push is still running in the background
	st := repoTarget("/r", f.now())
	st.Background = true
	sessionWith(t, sid, st)
	if reason, _ := stopOnce(t, f); !strings.Contains(reason, "not registered") {
		t.Fatal("background push dropped as not pushed")
	}
	if len(readSession(sid)) != 1 {
		t.Fatalf("target lost: %+v", readSession(sid))
	}
}

func TestBackgroundPushIsRecordedAndKeptForSameHead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), true)
	f := newFakeHook(nil)
	for _, command := range []string{"git push &", "gh pr ready 3"} { // the same head again, in the foreground
		if code := runHookPushed("claude", true, pushedInput(command, root), f.env(), &bytes.Buffer{}); code != 0 {
			t.Fatalf("%q: code=%d", command, code)
		}
		if s := readSession(sid); len(s) != 1 || !s[0].Background {
			t.Fatalf("%q: %+v", command, s)
		}
	}
}
