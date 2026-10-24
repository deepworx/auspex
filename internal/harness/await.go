package harness

import (
	"fmt"
	"testing"
	"time"
)

// AwaitTimeout bounds how long Await* helpers wait in real time.
const AwaitTimeout = 20 * time.Second

// clockStep is how far Await* helpers advance the fake clock per poll. It
// is at least one flush interval, so every poll lets pending batches flush.
const clockStep = time.Second

// Await polls cond until it reports done, advancing the fake clock between
// polls so time-driven work (flushes) happens. After AwaitTimeout it fails
// the test with the last status cond returned.
func (h *Harness) Await(t testing.TB, cond func() (done bool, status string)) {
	t.Helper()
	deadline := time.Now().Add(AwaitTimeout)
	for {
		done, status := cond()
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s: %s", AwaitTimeout, status)
		}
		h.Clock.Step(clockStep)
		time.Sleep(20 * time.Millisecond)
	}
}

// AwaitCount waits until the count query returns want, advancing the clock.
func (h *Harness) AwaitCount(t testing.TB, want uint64, query string, args ...any) {
	t.Helper()
	h.Await(t, func() (bool, string) {
		got := h.ClickHouse.Count(t, query, args...)
		return got == want, fmt.Sprintf("count = %d, want %d for %s", got, want, query)
	})
}
