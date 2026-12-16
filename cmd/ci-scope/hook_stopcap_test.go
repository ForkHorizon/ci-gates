// Tests that the Stop hook gives up before Claude Code overrides it.
package main

import "testing"

// Claude Code lets 8 Stop blocks in a row through (CLAUDE_CODE_STOP_HOOK_BLOCK_CAP); the last of them must stay
// free for a verdict that arrives after the hook's own blocks, or that verdict is overridden and lost.
func TestStopBlocksLeaveRoomBelowClaudeCodeCap(t *testing.T) {
	if maxStopBlocks+1 > 8 {
		t.Fatalf("maxStopBlocks = %d: a verdict shown after them would be Claude Code's 9th block", maxStopBlocks)
	}
}
