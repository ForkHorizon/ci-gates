// What ends a run early: the signals to it, and the end of the go run that started it.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// withSignals is cancelled by the signals that end a program. They stay handled until the process exits: a second one
// must not end it while the file is being put back. SIGHUP and SIGINT stay ignored if they were, as nohup wants;
// Go reports no other signal as ignored.
func withSignals(ctx context.Context) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	received := make(chan os.Signal, 1)
	for _, one := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		if !signal.Ignored(one) {
			signal.Notify(received, one)
		}
	}
	go func() {
		<-received
		cancel()
	}()
	return ctx
}

// endWithGoRun cancels the run when the go run that started it is gone: go run does not pass a SIGTERM on, and the
// tool would go on changing files unseen. Any other parent may end first, as a shell does with nohup.
func endWithGoRun(cancel func()) {
	parent := os.Getppid()
	name, err := exec.Command("ps", "-o", "comm=", "-p", fmt.Sprint(parent)).Output()
	if err != nil || filepath.Base(strings.TrimSpace(string(name))) != "go" {
		return
	}
	go func() {
		for os.Getppid() == parent {
			time.Sleep(200 * time.Millisecond)
		}
		cancel()
	}()
}
