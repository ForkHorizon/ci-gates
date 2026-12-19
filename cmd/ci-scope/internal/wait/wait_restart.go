// Joins the background doctor before the wait command exits.
package wait

import (
	"context"
)

type restartWorker struct {
	done chan struct{}
}

func (w *restartWorker) start(ctx context.Context, run func(context.Context)) {
	if w.done != nil {
		return
	}
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		run(ctx)
	}()
}

func (w *restartWorker) join() {
	if w.done != nil {
		<-w.done
	}
}
