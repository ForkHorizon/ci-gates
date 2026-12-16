// Tests that the Stop hook gives up before Claude Code overrides it.
package main

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Claude Code lets 8 Stop blocks in a row through (CLAUDE_CODE_STOP_HOOK_BLOCK_CAP); the last of them must stay
// free for a verdict that arrives after the hook's own blocks, or that verdict is overridden and lost.
func TestStopBlocksLeaveRoomBelowClaudeCodeCap(t *testing.T) {
	if maxStopBlocks+1 > 8 {
		t.Fatalf("maxStopBlocks = %d: a verdict shown after them would be Claude Code's 9th block", maxStopBlocks)
	}
}

// slowReader hands over its text only after a delay, like a client that closes stdin late.
type slowReader struct {
	delay time.Duration
	text  *strings.Reader
}

func (r *slowReader) Read(p []byte) (int, error) {
	time.Sleep(r.delay)
	r.delay = 0
	return r.text.Read(p)
}

func TestStopBudgetCountsSlowStdin(t *testing.T) {
	liveHome(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(10 * time.Second):
		case <-r.Context().Done():
		}
	})
	sessionWith(t, sid, repoTarget("/r", time.Now()))
	stdin := &slowReader{delay: 1500 * time.Millisecond, text: strings.NewReader(`{"session_id":"` + sid + `"}`)}
	started := time.Now()
	if code := runHook([]string{"stop"}, stdin, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 || time.Since(started) > stopBudget+500*time.Millisecond {
		t.Fatalf("code=%d took=%s", code, time.Since(started))
	}
}
