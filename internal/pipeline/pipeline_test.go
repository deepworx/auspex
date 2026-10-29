package pipeline_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/ledger"
	"github.com/deepworx/auspex/internal/pipeline"
	"github.com/deepworx/auspex/internal/row"
)

// writerFunc writes like the function it is.
type writerFunc func(ctx context.Context) error

func (w writerFunc) Write(ctx context.Context, _ []*row.Row) error { return w(ctx) }

// blocking holds every write until its context ends.
func blocking(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func defaultConfig() config.Pipeline {
	return config.Pipeline{
		QueueSize:     10,
		Inserters:     1,
		FlushRows:     1,
		FlushBytes:    1 << 20,
		FlushInterval: time.Hour,
		DrainBudget:   time.Second,
	}
}

type fixture struct {
	pipeline *pipeline.Pipeline
	ledger   *ledger.Ledger
	cancel   context.CancelFunc
	done     chan struct{}
}

func start(t *testing.T, cfg config.Pipeline, w pipeline.Writer) *fixture {
	t.Helper()
	reg := prometheus.NewRegistry()
	entries := ledger.New(reg)
	clk := clocktesting.NewFakeClock(time.Now())
	p := pipeline.New(cfg, clk, w, entries, slog.New(slog.DiscardHandler), reg)
	ctx, cancel := context.WithCancel(t.Context())
	f := &fixture{pipeline: p, ledger: entries, cancel: cancel, done: make(chan struct{})}
	go func() { _ = p.Run(ctx); close(f.done) }()
	t.Cleanup(func() {
		cancel()
		p.Close()
		<-f.done
	})
	return f
}

// enqueue receives n entries, as the Enrichment Stream does, and enqueues
// them.
func (f *fixture) enqueue(n int) {
	f.ledger.Receive(n)
	for range n {
		r := row.New()
		f.pipeline.Enqueue(&r)
	}
}

func (f *fixture) awaitCounts(t *testing.T, want ledger.Counts) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for got := f.ledger.Counts(); !reflect.DeepEqual(got, want); got = f.ledger.Counts() {
		if time.Now().After(deadline) {
			t.Fatalf("Counts() = %+v, want %+v", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWriteOutcomesMapToLedgerTransitions(t *testing.T) {
	cases := []struct {
		name     string
		write    writerFunc
		shutdown bool
		want     ledger.Counts
	}{
		{
			name:  "success inserts",
			write: func(context.Context) error { return nil },
			want:  ledger.Counts{Received: 1, Inserted: 1},
		},
		{
			name:  "rejection drops as sink_rejected",
			write: func(context.Context) error { return fmt.Errorf("code 27: %w", pipeline.ErrRejected) },
			want:  ledger.Counts{Received: 1, Dropped: map[ledger.Reason]int{ledger.SinkRejected: 1}},
		},
		{
			name:  "other errors drop as sink_unavailable",
			write: func(context.Context) error { return errors.New("connection refused") },
			want:  ledger.Counts{Received: 1, Dropped: map[ledger.Reason]int{ledger.SinkUnavailable: 1}},
		},
		{
			name: "any error after the drain budget drops as shutdown",
			write: func(ctx context.Context) error {
				<-ctx.Done()
				return fmt.Errorf("code 27: %w", pipeline.ErrRejected)
			},
			shutdown: true,
			want:     ledger.Counts{Received: 1, Dropped: map[ledger.Reason]int{ledger.Shutdown: 1}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := defaultConfig()
			cfg.DrainBudget = 10 * time.Millisecond
			f := start(t, cfg, tc.write)

			f.enqueue(1)
			if tc.shutdown {
				f.cancel()
			}

			f.awaitCounts(t, tc.want)
		})
	}
}

func TestFullQueueDropsNewestWithoutBlocking(t *testing.T) {
	t.Parallel()
	const queueSize, sent = 5, 20
	cfg := defaultConfig()
	cfg.QueueSize = queueSize
	release := make(chan struct{})
	f := start(t, cfg, writerFunc(func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}))

	enqueued := make(chan struct{})
	go func() { f.enqueue(sent); close(enqueued) }()
	select {
	case <-enqueued:
	case <-time.After(5 * time.Second):
		t.Fatal("Enqueue blocked while the writer is stuck")
	}

	// At most one entry sits in the inserter's batch, stuck in the write.
	full := f.ledger.Counts().Dropped[ledger.QueueFull]
	if full < sent-queueSize-1 || full > sent-queueSize {
		t.Errorf("queue_full drops = %d, want %d or %d", full, sent-queueSize-1, sent-queueSize)
	}

	close(release)
	f.awaitCounts(t, ledger.Counts{
		Received: sent,
		Inserted: sent - full,
		Dropped:  map[ledger.Reason]int{ledger.QueueFull: full},
	})
}

func TestDrainBudgetStartsWhenShutdownStarts(t *testing.T) {
	t.Parallel()
	const budget = 200 * time.Millisecond
	cfg := defaultConfig()
	cfg.DrainBudget = budget
	f := start(t, cfg, writerFunc(blocking))
	f.enqueue(1)

	f.cancel()
	f.awaitCounts(t, ledger.Counts{Received: 1, Dropped: map[ledger.Reason]int{ledger.Shutdown: 1}})

	f.pipeline.Close()
	select {
	case <-f.done:
	case <-time.After(budget):
		t.Fatal("Run did not return right after Close once the budget had elapsed")
	}
}

func TestEnqueueAfterCloseCountsAsShutdown(t *testing.T) {
	t.Parallel()
	f := start(t, defaultConfig(), writerFunc(blocking))
	f.cancel()
	f.pipeline.Close()
	<-f.done

	f.enqueue(1)

	want := ledger.Counts{Received: 1, Dropped: map[ledger.Reason]int{ledger.Shutdown: 1}}
	if got := f.ledger.Counts(); !reflect.DeepEqual(got, want) {
		t.Errorf("Counts() = %+v, want %+v", got, want)
	}
}
