package bridge

import (
	"context"
	"sync"
	"time"
)

// One worker serializes typing requests; cancellation interrupts in-flight HTTP.
// Start/Stop join the previous worker so a stopped timer cannot send again.
type typer struct {
	mu            sync.Mutex
	cancel        context.CancelFunc
	done          chan struct{}
	interval, max time.Duration
	send          func(context.Context)
}

func (t *typer) stopLocked() {
	if t.cancel != nil {
		t.cancel()
		<-t.done
		t.cancel = nil
	}
}
func (t *typer) Stop() { t.mu.Lock(); defer t.mu.Unlock(); t.stopLocked() }
func (t *typer) Start(parent context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopLocked()
	ctx, cancel := context.WithTimeout(parent, t.max)
	t.cancel = cancel
	t.done = make(chan struct{})
	done := t.done
	go func() {
		defer close(done)
		ticker := time.NewTicker(t.interval)
		defer ticker.Stop()
		for {
			if ctx.Err() != nil {
				return
			}
			t.send(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}
