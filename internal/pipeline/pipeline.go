// Package pipeline buffers rows between ingest and the sink. Enqueue never
// blocks: when the bounded queue is full the newest entry is dropped. A pool
// of inserters drains the queue, each into its own batch, and flushes it on
// a row limit, a byte limit or an interval, whichever comes first.
package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/metrics"
	"github.com/deepworx/auspex/internal/row"
)

// Writer persists one batch. An error wrapping ErrRejected means the
// warehouse refused the batch for good; any other error means it gave up
// reaching the warehouse.
type Writer interface {
	Write(ctx context.Context, rows []*row.Row) error
}

// ErrRejected marks a batch the warehouse will never accept.
var ErrRejected = errors.New("batch rejected")

// Flush triggers (label trigger of auspex_flushes_total).
const (
	TriggerRows     = "rows"
	TriggerBytes    = "bytes"
	TriggerInterval = "interval"
	TriggerShutdown = "shutdown"
)

// Pipeline is a bounded queue drained by a pool of inserters.
type Pipeline struct {
	cfg     config.Pipeline
	clock   clock.WithTicker
	writer  Writer
	logger  *slog.Logger
	queue   chan *row.Row
	dropped *metrics.Dropped
	metrics *pipelineMetrics

	// mu orders Enqueue before Close, so no row reaches the queue once the
	// inserters may have stopped draining it.
	mu      sync.RWMutex
	closed  bool
	closing chan struct{}
}

// New returns a pipeline writing to writer and registers its metrics.
// Entries it loses are counted in dropped.
func New(cfg config.Pipeline, clk clock.WithTicker, writer Writer, dropped *metrics.Dropped, logger *slog.Logger, reg prometheus.Registerer) *Pipeline {
	p := &Pipeline{
		cfg:     cfg,
		clock:   clk,
		writer:  writer,
		logger:  logger,
		queue:   make(chan *row.Row, cfg.QueueSize),
		dropped: dropped,
		closing: make(chan struct{}),
	}
	p.metrics = newMetrics(reg, cfg.QueueSize, func() int { return len(p.queue) })
	return p
}

// Enqueue adds a row, dropping it when the queue is full or as shutdown
// once the pipeline is closed.
func (p *Pipeline) Enqueue(r *row.Row) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		p.dropped.Add(metrics.DropShutdown, 1)
		return
	}
	p.metrics.inFlight.Inc()
	select {
	case p.queue <- r:
	default:
		p.metrics.inFlight.Dec()
		p.dropped.Add(metrics.DropQueueFull, 1)
	}
}

// Run drains the queue with the inserter pool until Close, then flushes
// what the queue and the batches hold and drops the remainder as shutdown.
// Cancelling ctx marks the start of shutdown: the drain budget counts from
// then, so the time until Close is spent from the same budget.
func (p *Pipeline) Run(ctx context.Context) error {
	writeCtx, expire := context.WithCancel(context.WithoutCancel(ctx))
	defer expire()
	go p.expireAfterBudget(ctx, writeCtx, expire)

	var wg sync.WaitGroup
	for range p.cfg.Inserters {
		wg.Go(func() { p.insert(writeCtx) })
	}
	wg.Wait()
	p.dropQueued()
	return nil
}

// Close stops accepting rows and lets Run drain and return. Rows enqueued
// afterwards are dropped as shutdown.
func (p *Pipeline) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		close(p.closing)
	}
}

// expireAfterBudget cancels writes once the drain budget after the start of
// shutdown has elapsed. The budget is wall-clock time, like the pod's
// termination grace period it must fit into.
func (p *Pipeline) expireAfterBudget(ctx, writeCtx context.Context, expire context.CancelFunc) {
	select {
	case <-ctx.Done():
	case <-p.closing:
	case <-writeCtx.Done():
		return
	}
	budget := time.NewTimer(p.cfg.DrainBudget)
	defer budget.Stop()
	select {
	case <-budget.C:
		expire()
	case <-writeCtx.Done():
	}
}

// insert batches until Close. Writes use writeCtx, so a batch in flight at
// shutdown keeps its chance within the drain budget.
func (p *Pipeline) insert(writeCtx context.Context) {
	ticker := p.clock.NewTicker(p.cfg.FlushInterval)
	defer ticker.Stop()

	b := &batch{}
	for {
		select {
		case r := <-p.queue:
			p.add(writeCtx, b, r)
		case <-ticker.C():
			p.flush(writeCtx, b, TriggerInterval)
		case <-p.closing:
			p.drain(writeCtx, b)
			return
		}
	}
}

func (p *Pipeline) drain(ctx context.Context, b *batch) {
	for ctx.Err() == nil {
		select {
		case r := <-p.queue:
			p.add(ctx, b, r)
		default:
			p.flush(ctx, b, TriggerShutdown)
			return
		}
	}
	p.drop(b, metrics.DropShutdown)
}

// dropQueued drops what the inserters left in the queue after the budget.
func (p *Pipeline) dropQueued() {
	n := 0
	for {
		select {
		case <-p.queue:
			n++
		default:
			p.dropped.Add(metrics.DropShutdown, n)
			p.metrics.inFlight.Sub(float64(n))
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
	if ctx.Err() != nil {
		p.drop(b, metrics.DropShutdown)
		return
	}
	p.metrics.flushes.WithLabelValues(trigger).Inc()
	p.metrics.batchRows.Observe(float64(n))
	p.metrics.batchBytes.Observe(float64(b.bytes))
	if err := p.writer.Write(ctx, b.rows); err != nil {
		reason := metrics.DropSinkUnavailable
		switch {
		case ctx.Err() != nil:
			reason = metrics.DropShutdown
		case errors.Is(err, ErrRejected):
			reason = metrics.DropSinkRejected
		}
		p.logger.Warn("dropping batch", "rows", n, "reason", reason, "error", err)
		p.drop(b, reason)
		return
	}
	p.metrics.inserted.Add(float64(n))
	p.metrics.inFlight.Sub(float64(n))
	b.reset()
}

func (p *Pipeline) drop(b *batch, reason string) {
	n := len(b.rows)
	p.dropped.Add(reason, n)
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
