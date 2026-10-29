package config

import (
	"errors"
	"time"
)

// Pipeline sizes the queue between ingest and the sink and the batches the
// inserters flush.
type Pipeline struct {
	// QueueSize is the per-replica queue capacity in entries.
	QueueSize int `yaml:"queue_size"`
	// Inserters is the number of workers draining the queue into batches.
	Inserters int `yaml:"inserters"`
	// A batch flushes on FlushRows rows, about FlushBytes encoded bytes or
	// FlushInterval, whichever comes first.
	FlushRows     int           `yaml:"flush_rows"`
	FlushBytes    int           `yaml:"flush_bytes"`
	FlushInterval time.Duration `yaml:"flush_interval"`
	// DrainBudget bounds, in wall-clock time from the start of shutdown, how
	// long stopping the ALS Front-End and inserting the queue and batches
	// may take. The remainder is dropped as shutdown.
	DrainBudget time.Duration `yaml:"drain_budget"`
}

func defaultPipeline() Pipeline {
	return Pipeline{
		QueueSize:     200_000,
		Inserters:     2,
		FlushRows:     50_000,
		FlushBytes:    8 << 20,
		FlushInterval: time.Second,
		DrainBudget:   20 * time.Second,
	}
}

func (p Pipeline) validate() []error {
	var errs []error
	if p.QueueSize < 1 {
		errs = append(errs, errors.New("pipeline.queue_size must be at least 1"))
	}
	if p.Inserters < 1 {
		errs = append(errs, errors.New("pipeline.inserters must be at least 1"))
	}
	if p.FlushRows < 1 {
		errs = append(errs, errors.New("pipeline.flush_rows must be at least 1"))
	}
	if p.FlushBytes < 1 {
		errs = append(errs, errors.New("pipeline.flush_bytes must be at least 1"))
	}
	if p.FlushInterval <= 0 {
		errs = append(errs, errors.New("pipeline.flush_interval must be positive"))
	}
	if p.DrainBudget <= 0 {
		errs = append(errs, errors.New("pipeline.drain_budget must be positive"))
	}
	return errs
}
