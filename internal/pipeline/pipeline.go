// Package pipeline buffers rows between ingest and the sink. Enqueue never
// blocks; an inserter drains the queue into batches and flushes them on an
// interval.
package pipeline

import (
	"context"
	"log/slog"
	"time"

	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/row"
)

// Writer persists one batch.
type Writer interface {
	Write(ctx context.Context, rows []*row.Row) error
}

// Settings size the pipeline.
type Settings struct {
	QueueSize     int
	FlushInterval time.Duration
}

// DefaultSettings are used until the pipeline is configurable.
var DefaultSettings = Settings{QueueSize: 200_000, FlushInterval: time.Second}

// Pipeline is a bounded queue drained by one inserter.
type Pipeline struct {
	settings Settings
	clock    clock.WithTicker
	writer   Writer
	logger   *slog.Logger
	queue    chan *row.Row
}

// New returns a pipeline writing to writer.
func New(settings Settings, clk clock.WithTicker, writer Writer, logger *slog.Logger) *Pipeline {
	return &Pipeline{
		settings: settings,
		clock:    clk,
		writer:   writer,
		logger:   logger,
		queue:    make(chan *row.Row, settings.QueueSize),
	}
}

// Enqueue adds a row, dropping it when the queue is full.
func (p *Pipeline) Enqueue(r *row.Row) {
	select {
	case p.queue <- r:
	default:
		p.logger.Debug("queue full, dropping entry")
	}
}

// Run drains the queue until ctx is cancelled, then flushes what it holds.
func (p *Pipeline) Run(ctx context.Context) error {
	ticker := p.clock.NewTicker(p.settings.FlushInterval)
	defer ticker.Stop()

	var batch []*row.Row
	for {
		select {
		case r := <-p.queue:
			batch = append(batch, r)
		case <-ticker.C():
			batch = p.flush(ctx, batch)
		case <-ctx.Done():
			p.drain(&batch)
			p.flush(context.WithoutCancel(ctx), batch)
			return nil
		}
	}
}

func (p *Pipeline) drain(batch *[]*row.Row) {
	for {
		select {
		case r := <-p.queue:
			*batch = append(*batch, r)
		default:
			return
		}
	}
}

func (p *Pipeline) flush(ctx context.Context, batch []*row.Row) []*row.Row {
	if len(batch) == 0 {
		return batch
	}
	if err := p.writer.Write(ctx, batch); err != nil {
		p.logger.Warn("dropping batch", "rows", len(batch), "error", err)
	}
	return batch[:0]
}
