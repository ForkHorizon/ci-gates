// The marked block of instructions in CLAUDE.md and AGENTS.md.
package agenthooks

import (
	"errors"
	"strings"
)

const (
	beginMarker = "<!-- ci-scope:begin -->"
	endMarker   = "<!-- ci-scope:end -->"
)

// blockSpan finds the block, its line end included.
func blockSpan(text string) (start, end int, found bool, err error) {
	begins, ends := strings.Count(text, beginMarker), strings.Count(text, endMarker)
	if begins == 0 && ends == 0 {
		return 0, 0, false, nil
	}
	start, end = strings.Index(text, beginMarker), strings.Index(text, endMarker)
	if begins != 1 || ends != 1 || end < start {
		return 0, 0, false, errors.New("its ci-scope markers are broken; fix or remove them by hand")
	}
	end += len(endMarker)
	for _, newline := range []string{"\r\n", "\n"} {
		if strings.HasPrefix(text[end:], newline) {
			return start, end + len(newline), true, nil
		}
	}
	return start, end, true, nil
}

// setBlock replaces the block in place or appends it, or removes it when body is "". Appending adds one newline
// before the block, so removing the block gives back the text exactly as it was.
func setBlock(text, body string) (string, error) {
	start, end, found, err := blockSpan(text)
	if err != nil {
		return "", err
	}
	block := ""
	if body != "" {
		block = beginMarker + "\n" + body + endMarker + "\n"
	}
	if !found {
		if block != "" && text != "" {
			text += "\n"
		}
		return text + block, nil
	}
	before, after, separator := text[:start], text[end:], "\n"
	// an editor turned the whole file, our block included, into CRLF: keep it so; our separator is CRLF then too
	if strings.HasPrefix(text[start:], beginMarker+"\r\n") {
		separator = "\r\n"
		block = strings.ReplaceAll(block, "\n", separator)
	}
	if block == "" && after == "" {
		before = strings.TrimSuffix(before, separator)
	}
	return before + block + after, nil
}
