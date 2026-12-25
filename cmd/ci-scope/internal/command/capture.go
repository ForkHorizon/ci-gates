// What is kept of a command's output: a temporary file up to a limit, so a noisy command cannot fill this process's
// memory, and its lines one by one.
package command

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const maxLine = 64 << 10 // bytes of one line that are kept for the line hook

// capture takes stdout and stderr of one command. os/exec writes from one goroutine, which ends before Wait returns.
type capture struct {
	file  *os.File
	size  int64
	limit int64
	err   error // the file could not be written
	stop  context.CancelCauseFunc
	line  func(text string) // nil: nobody wants the lines
	rest  []byte            // the unfinished line, at most maxLine bytes of it
}

// Write never fails: past the limit the output is dropped until the killed command is gone.
func (c *capture) Write(chunk []byte) (int, error) {
	if c.err != nil || c.size > c.limit {
		return len(chunk), nil
	}
	c.size += int64(len(chunk))
	if _, c.err = c.file.Write(chunk); c.err != nil {
		c.stop(c.err)
		return len(chunk), nil
	}
	if c.size > c.limit {
		c.stop(errSize)
	}
	if c.line != nil {
		c.split(chunk)
	}
	return len(chunk), nil
}

// split ends a line at a bare \r too: cargo redraws its bar with it.
func (c *capture) split(chunk []byte) {
	for {
		end := bytes.IndexAny(chunk, "\r\n")
		part := chunk
		if end >= 0 {
			part = chunk[:end]
		}
		c.rest = append(c.rest, part[:min(len(part), maxLine-len(c.rest))]...)
		if end < 0 {
			return
		}
		c.line(decode(c.rest))
		c.rest, chunk = c.rest[:0], chunk[end+1:]
	}
}

// kept is the last maxOutput characters without redraws. It reads more than that: the redraws are dropped later.
func (c *capture) kept() (string, error) {
	start := max(0, c.size-maxOutput*16)
	data, err := io.ReadAll(io.NewSectionReader(c.file, start, c.size-start))
	return result.Tail(withoutRedraws(decode(data)), maxOutput), err
}

// decode is bytes.decode("utf-8", errors="replace"): one U+FFFD for each broken character, not for each of its bytes.
func decode(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			for size < len(data) && !utf8.FullRune(data[:size+1]) {
				size++
			}
		}
		out.WriteRune(r)
		data = data[size:]
	}
	return out.String()
}

// withoutRedraws keeps of each line only what follows its last bare \r: cargo's build bar ends each state with one.
func withoutRedraws(text string) string {
	if !strings.Contains(text, "\r") {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		body, windows := strings.CutSuffix(line, "\r")
		lines[i] = body[strings.LastIndex(body, "\r")+1:]
		if windows {
			lines[i] += "\r"
		}
	}
	return strings.Join(lines, "\n")
}
