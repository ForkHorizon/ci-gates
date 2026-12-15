// Covers worker lifecycle and Unicode rendering from round eight.
package main

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestOneLinePreservesUnicodeCharacters(t *testing.T) {
	text := strings.Repeat("é", 121)
	got := oneLine(text, 240)
	if got != text || !utf8.ValidString(got) {
		t.Fatalf("short Unicode text was clipped: %q", got)
	}
	got = oneLine(strings.Repeat("é", 241), 240)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 240 {
		t.Fatalf("invalid clipped text: %q", got)
	}
}

func TestRestartWorkerJoinsBeforeExit(t *testing.T) {
	var worker restartWorker
	started, release, joined := make(chan struct{}), make(chan struct{}), make(chan struct{})
	worker.start(context.Background(), func(context.Context) {
		close(started)
		<-release
	})
	<-started
	go func() {
		worker.join()
		close(joined)
	}()
	select {
	case <-joined:
		close(release)
		t.Fatal("join returned while restart was still running")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Fatal("restart worker did not finish")
	}
}
