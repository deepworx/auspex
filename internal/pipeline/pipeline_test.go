package pipeline_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/metrics"
	"github.com/deepworx/auspex/internal/pipeline"
	"github.com/deepworx/auspex/internal/row"
)

// blockingWriter holds every write until its context ends.
type blockingWriter struct{}

func (blockingWriter) Write(ctx context.Context, _ []*row.Row) error {
	<-ctx.Done()
	return ctx.Err()
}

type fixture struct {
	pipeline *pipeline.Pipeline
	registry *prometheus.Registry
	cancel   context.CancelFunc
	done     chan struct{}
}

func start(t *testing.T, budget time.Duration) *fixture {
	t.Helper()
	cfg := config.Pipeline{
		QueueSize:     10,
		Inserters:     1,
		FlushRows:     1,
		FlushBytes:    1 << 20,
		FlushInterval: time.Hour,
		DrainBudget:   budget,
	}
	reg := prometheus.NewRegistry()
	clk := clocktesting.NewFakeClock(time.Now())
	p := pipeline.New(cfg, clk, blockingWriter{}, metrics.NewDropped(reg), slog.New(slog.DiscardHandler), reg)
	ctx, cancel := context.WithCancel(t.Context())
	f := &fixture{pipeline: p, registry: reg, cancel: cancel, done: make(chan struct{})}
	go func() { _ = p.Run(ctx); close(f.done) }()
	t.Cleanup(func() {
		cancel()
		p.Close()
		<-f.done
	})
	return f
}

func TestDrainBudgetStartsWhenShutdownStarts(t *testing.T) {
	const budget = 200 * time.Millisecond
	f := start(t, budget)
	r := row.New()
	f.pipeline.Enqueue(&r)

	f.cancel()
	awaitValue(t, f.registry, 1, "auspex_entries_dropped_total", "shutdown")

	f.pipeline.Close()
	select {
	case <-f.done:
	case <-time.After(budget):
		t.Fatal("Run did not return right after Close once the budget had elapsed")
	}
	assertValue(t, f.registry, 0, "auspex_entries_in_flight", "")
}

func TestEnqueueAfterCloseCountsAsShutdown(t *testing.T) {
	f := start(t, time.Second)
	f.cancel()
	f.pipeline.Close()
	<-f.done

	r := row.New()
	f.pipeline.Enqueue(&r)

	assertValue(t, f.registry, 1, "auspex_entries_dropped_total", "shutdown")
	assertValue(t, f.registry, 0, "auspex_entries_in_flight", "")
}

func awaitValue(t *testing.T, reg prometheus.Gatherer, want float64, name, reason string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for value(t, reg, name, reason) != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s{reason=%q} = %v, want %v", name, reason, value(t, reg, name, reason), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertValue(t *testing.T, reg prometheus.Gatherer, want float64, name, reason string) {
	t.Helper()
	if got := value(t, reg, name, reason); got != want {
		t.Errorf("%s{reason=%q} = %v, want %v", name, reason, got, want)
	}
}

// value reads a counter or gauge, selecting the series by its reason label
// when reason is set.
func value(t *testing.T, reg prometheus.Gatherer, name, reason string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, m := range family.GetMetric() {
			if reason != "" && !hasReason(m.GetLabel(), reason) {
				continue
			}
			if c := m.GetCounter(); c != nil {
				return c.GetValue()
			}
			return m.GetGauge().GetValue()
		}
	}
	t.Fatalf("metric %s not found", name)
	return 0
}

func hasReason(labels []*dto.LabelPair, reason string) bool {
	for _, l := range labels {
		if l.GetName() == "reason" && l.GetValue() == reason {
			return true
		}
	}
	return false
}
