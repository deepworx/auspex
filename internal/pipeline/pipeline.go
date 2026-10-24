// Package pipeline buffers rows between ingest and the sink. Enqueue never
// blocks: when the bounded queue is full the newest entry is dropped. A pool
// of inserters drains the queue, each into its own batch, and flushes it on
// a row limit, a byte limit or an interval, whichever comes first.
package pipeline

import (
	"context"
	"log/slog"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/row"
)

// Writer persists one batch.
type Writer interface {
	Write(ctx context.Context, rows []*row.Row) error
}

// Flush triggers (label trigger of auspex_flushes_total).
const (
	TriggerRows     = "rows"
	TriggerBytes    = "bytes"
	TriggerInterval = "interval"
	TriggerShutdown = "shutdown"
)

// Drop reasons (label reason of auspex_entries_dropped_total).
const (
	ReasonQueueFull       = "queue_full"
	ReasonSinkUnavailable = "sink_unavailable"
)

// Pipeline is a bounded queue drained by a pool of inserters.
type Pipeline struct {
	cfg     config.Pipeline
	clock   clock.WithTicker
	writer  Writer
	logger  *slog.Logger
	queue   chan *row.Row
	metrics *pipelineMetrics
}

// New returns a pipeline writing to writer and registers its metrics.
func New(cfg config.Pipeline, clk clock.WithTicker, writer Writer, logger *slog.Logger, reg prometheus.Registerer) *Pipeline {
	p := &Pipeline{
		cfg:    cfg,
		clock:  clk,
		writer: writer,
		logger: logger,
		queue:  make(chan *row.Row, cfg.QueueSize),
	}
	p.metrics = newMetrics(reg, cfg.QueueSize, func() int { return len(p.queue) })
	return p
}

// Enqueue adds a row, dropping it when the queue is full.
func (p *Pipeline) Enqueue(r *row.Row) {
	p.metrics.received.Inc()
	p.metrics.inFlight.Inc()
	select {
	case p.queue <- r:
	default:
		p.metrics.inFlight.Dec()
		p.metrics.dropped.WithLabelValues(ReasonQueueFull).Inc()
	}
}

// Run drains the queue with the inserter pool until ctx is cancelled, then
// flushes what the queue and the batches hold.
func (p *Pipeline) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for range p.cfg.Inserters {
		wg.Go(func() { p.insert(ctx) })
	}
	wg.Wait()
	return nil
}

func (p *Pipeline) insert(ctx context.Context) {
	ticker := p.clock.NewTicker(p.cfg.FlushInterval)
	defer ticker.Stop()

	b := &batch{}
	for {
		select {
		case r := <-p.queue:
			p.add(ctx, b, r)
		case <-ticker.C():
			p.flush(ctx, b, TriggerInterval)
		case <-ctx.Done():
			p.drain(context.WithoutCancel(ctx), b)
			return
		}
	}
}

func (p *Pipeline) drain(ctx context.Context, b *batch) {
	for {
		select {
		case r := <-p.queue:
			p.add(ctx, b, r)
		default:
			p.flush(ctx, b, TriggerShutdown)
			return
		}
	}
}

// add appends r and flushes once the batch reaches a limit.
func (p *Pipeline) add(ctx context.Context, b *batch, r *row.Row) {
	b.rows = append(b.rows, r)
	b.bytes += encodedSize(r)
	switch {
	case len(b.rows) >= p.cfg.FlushRows:
		p.flush(ctx, b, TriggerRows)
	case b.bytes >= p.cfg.FlushBytes:
		p.flush(ctx, b, TriggerBytes)
	}
}

func (p *Pipeline) flush(ctx context.Context, b *batch, trigger string) {
	n := len(b.rows)
	if n == 0 {
		return
	}
	p.metrics.flushes.WithLabelValues(trigger).Inc()
	p.metrics.batchRows.Observe(float64(n))
	if err := p.writer.Write(ctx, b.rows); err != nil {
		p.logger.Warn("dropping batch", "rows", n, "error", err)
		p.metrics.dropped.WithLabelValues(ReasonSinkUnavailable).Add(float64(n))
	} else {
		p.metrics.inserted.Add(float64(n))
	}
	p.metrics.inFlight.Sub(float64(n))
	b.reset()
}

// batch is the rows one inserter holds and their estimated encoded size.
type batch struct {
	rows  []*row.Row
	bytes int
}

func (b *batch) reset() {
	b.rows = b.rows[:0]
	b.bytes = 0
}
