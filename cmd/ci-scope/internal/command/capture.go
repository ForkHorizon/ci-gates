// What is read of a command's output: its size, its lines while it runs, and in the end its tail. The output is in a
// temporary file, so a noisy command cannot fill this process's memory.
package command

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const (
	maxLine = 8 << 20 // bytes of one line that are kept for the line hook: an answer of a model is one line
	oneRead = 64 << 10
)

// capture reads the file a command writes its stdout and stderr to.
type capture struct {
	file  *os.File
	apart *os.File // of the stdout when that is not in file, else nil; only its size counts here
	seen  int64    // the lines up to here are read
	line  func(text string)
	rest  []byte // the unfinished line, at most maxLine bytes of it
}

// watch looks at the output until the function it returns is called, which looks a last time. Size and lines have a
// goroutine each: a slow line hook must not hold up the size limit.
func (c *capture) watch(limit int64, tooLong func(), events *relay) (finish func()) {
	ended := make(chan struct{})
	var looks sync.WaitGroup
	looks.Go(func() {
		every(ended, func() {
			if c.size()+sizeOf(c.apart) > limit {
				tooLong()
			}
		})
	})
	if events.wanted() {
		looks.Go(func() {
			defer func() {
				if failure := recover(); failure != nil { // of the line hook: it ends this process, not its commands
					running.stop()
					panic(failure)
				}
			}()
			look := func() { c.read(limit); events.send(); events.tick() }
			every(ended, look)
			look()
		})
	}
	return func() { close(ended); looks.Wait() }
}

func every(ended <-chan struct{}, look func()) {
	ticker := time.NewTicker(lookGap)
	defer ticker.Stop()
	for {
		select {
		case <-ended:
			return
		case <-ticker.C:
			look()
		}
	}
}

func (c *capture) size() int64 { return sizeOf(c.file) }

// sizeOf is 0 for no file.
func sizeOf(file *os.File) int64 {
	info, err := file.Stat()
	if err != nil {
		return 0
	}
	return info.Size()
}

// read gives the new lines up to the size of now: a process the command left behind may go on writing. It never passes
// the capture limit: a file with a hole has any size, and nothing stops this reader once the command has ended.
func (c *capture) read(limit int64) {
	end := min(c.size(), limit)
	if c.seen >= end {
		return
	}
	chunk := make([]byte, oneRead)
	for c.seen < end {
		size, err := c.file.ReadAt(chunk[:min(oneRead, end-c.seen)], c.seen)
		c.seen += int64(size)
		c.split(chunk[:size])
		if err != nil {
			return
		}
	}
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
	info, err := c.file.Stat()
	if err != nil {
		return "", err
	}
	start := max(0, info.Size()-maxOutput*16)
	data, err := io.ReadAll(io.NewSectionReader(c.file, start, info.Size()-start))
	return result.Tail(withoutRedraws(decode(data)), maxOutput), err
}

func decode(data []byte) string { return result.Decode(data) }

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
