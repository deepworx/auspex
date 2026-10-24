package harness

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stopTimeout bounds how long the harness waits for the service to stop.
const stopTimeout = 30 * time.Second

// StartShutdown triggers the shutdown main runs on SIGTERM without waiting
// for it. The admin port keeps serving until the pipeline has drained.
func (h *Harness) StartShutdown() {
	h.startOnce.Do(func() {
		h.shutdownStart = time.Now()
		h.cancel()
	})
}

// AwaitShutdown waits until the service has stopped and returns the real
// time since StartShutdown. Afterwards Scrape reads the final metrics from
// the registry.
func (h *Harness) AwaitShutdown(t testing.TB) time.Duration {
	t.Helper()
	h.StartShutdown()
	h.stopOnce.Do(func() {
		select {
		case err := <-h.done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("service stopped with error: %v", err)
			}
		case <-time.After(stopTimeout):
			t.Errorf("service did not stop within %s", stopTimeout)
		}
		h.stopTook = time.Since(h.shutdownStart)
		h.stopped.Store(true)
	})
	return h.stopTook
}

// Shutdown runs the SIGTERM shutdown to completion and returns how long it
// took.
func (h *Harness) Shutdown(t testing.TB) time.Duration {
	t.Helper()
	h.StartShutdown()
	return h.AwaitShutdown(t)
}

type lifecycle struct {
	cancel        context.CancelFunc
	done          chan error
	startOnce     sync.Once
	stopOnce      sync.Once
	shutdownStart time.Time
	stopTook      time.Duration
	stopped       atomic.Bool
}
