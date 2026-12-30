// Tests the lines and the JSON that tell a reader about a paused Mac, earlier pauses and the Mac's temperature.
package core

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func printPause(t *testing.T, job, extra map[string]any, jsonMode bool) (int, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	target := Target{Repository: "owner/repo", Head: testHead, Flags: []string{"--root", "/tmp/a b", "--head", testHead}}
	reply := pauseReply(job, extra)
	var out bytes.Buffer
	code := Output(&out, Classify(reply, target, pauseNow, nil), &target, OutputView{Reply: reply, Now: pauseNow, JSON: jsonMode})
	return code, out.String()
}

func TestStatusOfAPausedMac(t *testing.T) {
	pause := map[string]any{"reason": "lid-closed", "since": float64(pauseNow - 600_000)}
	code, out := printPause(t, map[string]any{"status": "queued"}, map[string]any{"agentPause": pause}, false)
	want := "CI Scope: QUEUED — waiting for the Mac: the lid is closed since 10m00s\n" +
		"next: the Mac paused CI Scope (the lid is closed); the check goes on by itself when the Mac can work again; " +
		"tell the owner only if that is unexpected, then run ci-scope wait --root '/tmp/a b' --head " + testHead + " (Bash timeout 600000 ms)\n"
	if code != 3 || out != want {
		t.Fatalf("exit=%d output=%q", code, out)
	}
}

func TestHistoryLines(t *testing.T) {
	last := map[string]any{"reason": "sleep", "at": float64(pauseNow - 300_000)}
	hot := map[string]any{"thermal": map[string]any{"maxC": 97.0, "maxLevel": "serious"}}
	paused, temperature := "paused by the Mac 2 times before (last: sleep, 5m00s ago)", "Mac temperature during the check: max 97 °C, level serious"
	for _, tc := range []struct {
		name string
		job  map[string]any
		want []string
	}{
		{"finished", map[string]any{"status": "succeeded", "returns": 2.0, "lastReturn": last, "report": hot}, []string{paused, temperature}},
		{"failed", map[string]any{"status": "failed", "report": hot}, []string{temperature}},
		{"running", map[string]any{"status": "running", "returns": 2.0, "lastReturn": last, "report": hot}, []string{paused}},
		{"leased", map[string]any{"status": "leased", "returns": 2.0, "lastReturn": last, "report": hot}, []string{paused}},
		{"queued", map[string]any{"status": "queued", "returns": 2.0, "lastReturn": last, "report": hot}, nil},
		{"once, no last", map[string]any{"status": "running", "returns": 1.0}, []string{"paused by the Mac 1 time before"}},
		{"bad last", map[string]any{"status": "running", "returns": 1.0, "lastReturn": map[string]any{"reason": "bored", "at": 1.0}}, []string{"paused by the Mac 1 time before"}},
		{"never", map[string]any{"status": "succeeded", "returns": 0.0}, nil},
		{"level only", map[string]any{"status": "succeeded", "report": map[string]any{"thermal": map[string]any{"maxLevel": "fair"}}}, []string{"Mac temperature during the check: level fair"}},
		{"unknown level", map[string]any{"status": "succeeded", "report": map[string]any{"thermal": map[string]any{"maxC": 90.0, "maxLevel": "x"}}}, nil},
		{"no job", nil, nil},
	} {
		if got := historyLines(tc.job, pauseNow); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
}

func TestHistoryFollowsTheCheckLines(t *testing.T) {
	job := map[string]any{"status": "succeeded", "returns": 1.0, "report": map[string]any{
		"checks":  []any{map[string]any{"id": "tests", "status": "passed", "detail": "ok"}},
		"thermal": map[string]any{"maxC": 88.0, "maxLevel": "fair"}}}
	_, out := printPause(t, job, nil, false)
	want := "  tests  passed  ok\npaused by the Mac 1 time before\nMac temperature during the check: max 88 °C, level fair\nnext: "
	if !strings.Contains(out, want) {
		t.Fatalf("output=%q", out)
	}
}

func TestJSONCarriesThePause(t *testing.T) {
	job := func() map[string]any {
		return map[string]any{"status": "queued", "returns": 2.0, "report": map[string]any{"thermal": map[string]any{"maxLevel": "fair"}}}
	}
	_, out := printPause(t, job(), map[string]any{"agentPause": map[string]any{"reason": "heat", "since": 5.0}}, true)
	for _, part := range []string{`"agentPause":{"reason":"heat","since":5}`, `"returns":2`, `"thermal":{"maxLevel":"fair"}`, `"state":"QUEUED"`} {
		if !strings.Contains(out, part) {
			t.Errorf("no %s in %s", part, out)
		}
	}
	_, out = printPause(t, job(), nil, true)
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatal(err)
	}
	if value, present := payload["agentPause"]; !present || value != nil || payload["state"] != "AGENT-OFFLINE" {
		t.Fatalf("old server: %s", out)
	}
}
