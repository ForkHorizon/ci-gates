//go:build darwin || linux || freebsd

// Reads a push that Claude Code moved to the background when its Bash call hit the timeout: the client writes
// the command's output to a file, appends "[exited with code N]" when the command ends, and starts a new turn.
package hook

import (
	"bytes"
	"os"
	"strconv"
	"syscall"
	"time"
)

// endLine tells whether the file's last line is one Claude Code appends when a background command ends
// ("[exited with code N]") or is killed ("[killed]"). Only the last line counts: the command's own output may quote
// such a line while it still runs.
func endLine(tail []byte) bool {
	tail = bytes.TrimRight(tail, "\n")
	last := tail[bytes.LastIndexByte(tail, '\n')+1:] // a command with no output: the line starts the file
	if string(last) == "[killed]" {
		return true
	}
	code, ok := bytes.CutPrefix(last, []byte("[exited with code "))
	code, closed := bytes.CutSuffix(code, []byte("]"))
	if !ok || !closed {
		return false
	}
	_, err := strconv.Atoi(string(code))
	return err == nil
}

// backgroundPush tells whether the client's background command that pushed st is still running, or when it ended
// (zero: unknown, no such command, or the file cannot be read). "Running" ends waiterLimit after the push: a file
// that never gets the line (another client format, a killed client) must not hold the target forever.
func backgroundPush(st sessionTarget, now time.Time) (running bool, ended time.Time) {
	if st.BackgroundOutput == "" {
		return false, time.Time{}
	}
	// Non-blocking and regular files only: the path came from the hook's stdin, and a FIFO would hang the hook.
	f, err := os.OpenFile(st.BackgroundOutput, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, time.Time{}
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false, time.Time{}
	}
	tail := make([]byte, min(info.Size(), 64)) // "\n[exited with code 137]\n" and some slack
	if _, err := f.ReadAt(tail, info.Size()-int64(len(tail))); err != nil {
		return false, time.Time{}
	}
	if endLine(tail) {
		if !info.ModTime().After(time.UnixMilli(st.PushedAt)) { // an earlier command's file says nothing of this push
			return false, time.Time{}
		}
		return false, info.ModTime() // the line is the file's last write
	}
	return now.Sub(time.UnixMilli(st.PushedAt)) < waiterLimit, time.Time{}
}

// pushWindowStart is when the 90 s window for a job to appear starts: at the push, or at the end of the client's
// background command that ran it, whichever is later.
func pushWindowStart(st sessionTarget, ended time.Time) time.Time {
	if pushed := time.UnixMilli(st.PushedAt); !ended.After(pushed) {
		return pushed
	}
	return ended
}
