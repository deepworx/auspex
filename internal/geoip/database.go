package geoip

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"
	"k8s.io/utils/clock"
)

// retryInterval caps the wait after a failed refresh, so a database missed
// at startup does not stay away for a whole poll interval.
const retryInterval = time.Minute

// Reload results (label result).
const (
	reloadSuccess = "success"
	reloadFailure = "failure"
)

// source supplies the versions of one MMDB.
type source interface {
	// latest returns the MMDB if it is a version not returned before, and
	// nil data if there is none. A version counts as returned before it is
	// validated, so a bad one is rejected once rather than on every poll.
	latest(ctx context.Context) ([]byte, error)
}

// database is one MMDB, held in memory. The reader is swapped atomically, so
// a lookup sees either the old or the new database, never a half-loaded one.
// Replaced readers need no Close and stay valid for lookups still running on
// them.
type database struct {
	name     string
	source   source // nil when this database is not configured
	interval time.Duration
	metrics  metrics
	logger   *slog.Logger

	reader atomic.Pointer[maxminddb.Reader]
}

func newDatabase(name string, src source, interval time.Duration, m metrics, logger *slog.Logger) *database {
	m.loaded.WithLabelValues(name).Set(0)
	m.buildTimestamp.WithLabelValues(name).Set(0)
	m.reloads.WithLabelValues(name, reloadSuccess)
	m.reloads.WithLabelValues(name, reloadFailure)
	for _, result := range []string{resultFound, resultNotFound, resultNotPublic} {
		m.lookups.WithLabelValues(name, result)
	}
	return &database{name: name, source: src, interval: interval, metrics: m, logger: logger.With("database", name)}
}

// watch refreshes the database until ctx is cancelled.
func (d *database) watch(ctx context.Context, clk clock.Clock) {
	for {
		wait := d.interval
		if err := d.refresh(ctx); err != nil {
			wait = min(wait, retryInterval)
		}
		select {
		case <-ctx.Done():
			return
		case <-clk.After(wait):
		}
	}
}

// refresh swaps in a new version from the source, if there is one. A failed
// fetch or load keeps the current database and is returned; one cut short by
// ctx is not counted.
func (d *database) refresh(ctx context.Context) error {
	if d.source == nil {
		return nil
	}
	data, err := d.source.latest(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && data == nil {
		return nil
	}
	var reader *maxminddb.Reader
	if err == nil {
		reader, err = maxminddb.OpenBytes(data)
	}
	if err != nil {
		d.metrics.reloads.WithLabelValues(d.name, reloadFailure).Inc()
		d.logger.Error("load MMDB, keeping the previous database", "error", err)
		return err
	}
	d.reader.Store(reader)
	d.metrics.reloads.WithLabelValues(d.name, reloadSuccess).Inc()
	d.metrics.loaded.WithLabelValues(d.name).Set(1)
	d.metrics.buildTimestamp.WithLabelValues(d.name).Set(float64(reader.Metadata.BuildEpoch))
	d.logger.Info("loaded MMDB", "type", reader.Metadata.DatabaseType, "build", reader.Metadata.BuildTime())
	return nil
}

// fileSource reads an MMDB from a local path. A missing file is no new
// version.
type fileSource struct {
	path   string
	logger *slog.Logger
	// attempted is the file version last returned.
	attempted fs.FileInfo
}

func newFileSource(path string, logger *slog.Logger) source {
	if path == "" {
		return nil
	}
	return &fileSource{path: path, logger: logger}
}

func (s *fileSource) latest(context.Context) ([]byte, error) {
	info, err := os.Stat(s.path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.logger.Warn("stat MMDB", "error", err)
		}
		return nil, nil
	}
	if s.attempted != nil && os.SameFile(s.attempted, info) &&
		s.attempted.ModTime().Equal(info.ModTime()) && s.attempted.Size() == info.Size() {
		return nil, nil
	}
	s.attempted = info
	return os.ReadFile(s.path)
}
