package geoip

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"sync/atomic"

	"github.com/oschwald/maxminddb-golang/v2"
)

// Reload results (label result).
const (
	reloadSuccess = "success"
	reloadFailure = "failure"
)

// database is one MMDB file. The reader is swapped atomically, so a lookup
// sees either the old or the new database, never a half-loaded one. The file
// is read into memory rather than mmapped: replaced readers need no Close
// and stay valid for lookups still running on them.
type database struct {
	name    string
	path    string
	metrics metrics
	logger  *slog.Logger

	reader atomic.Pointer[maxminddb.Reader]
	// attempted is the file version last loaded or rejected, so a bad file
	// is counted once rather than on every poll.
	attempted fs.FileInfo
}

func newDatabase(name, path string, m metrics, logger *slog.Logger) *database {
	m.loaded.WithLabelValues(name).Set(0)
	m.buildTimestamp.WithLabelValues(name).Set(0)
	m.reloads.WithLabelValues(name, reloadSuccess)
	m.reloads.WithLabelValues(name, reloadFailure)
	for _, result := range []string{resultFound, resultNotFound, resultNotPublic} {
		m.lookups.WithLabelValues(name, result)
	}
	return &database{name: name, path: path, metrics: m, logger: logger.With("database", name, "path", path)}
}

// refresh loads the file if it changed since the last attempt. A missing
// file or a failed load keeps the current database.
func (d *database) refresh() {
	if d.path == "" {
		return
	}
	info, err := os.Stat(d.path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			d.logger.Warn("stat MMDB", "error", err)
		}
		return
	}
	if d.attempted != nil && os.SameFile(d.attempted, info) &&
		d.attempted.ModTime().Equal(info.ModTime()) && d.attempted.Size() == info.Size() {
		return
	}
	d.attempted = info

	reader, err := open(d.path)
	if err != nil {
		d.metrics.reloads.WithLabelValues(d.name, reloadFailure).Inc()
		d.logger.Error("load MMDB, keeping the previous database", "error", err)
		return
	}
	d.reader.Store(reader)
	d.metrics.reloads.WithLabelValues(d.name, reloadSuccess).Inc()
	d.metrics.loaded.WithLabelValues(d.name).Set(1)
	d.metrics.buildTimestamp.WithLabelValues(d.name).Set(float64(reader.Metadata.BuildEpoch))
	d.logger.Info("loaded MMDB", "type", reader.Metadata.DatabaseType, "build", reader.Metadata.BuildTime())
}

func open(path string) (*maxminddb.Reader, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return maxminddb.OpenBytes(data)
}
