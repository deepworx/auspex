// Package sink writes batches of Enriched Access Logs into ClickHouse over
// HTTP(S) with clickhouse-go.
package sink

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/pipeline"
	"github.com/deepworx/auspex/internal/row"
)

// Backoff between attempts doubles from initialBackoff up to maxBackoff.
const (
	initialBackoff = time.Second
	maxBackoff     = 30 * time.Second
)

// ClickHouse inserts batches into <database>.<table>.
type ClickHouse struct {
	warehouse warehouse
	table     string
	// columns caches the names and types of row.Columns, so an insert is a
	// single request instead of a DESCRIBE plus the insert.
	columns atomic.Pointer[[]clickhouse.ColumnNameAndType]
	cfg     config.ClickHouse
	clock   clock.Clock
	metrics *sinkMetrics
}

// warehouse is what the sink needs from ClickHouse. driverWarehouse is the
// production implementation; tests substitute a fake.
type warehouse interface {
	// describe returns the type of every column of the table by name.
	describe(ctx context.Context) (map[string]string, error)
	// send inserts rows as one batch with the given column types. Resending
	// with the same token lets ClickHouse deduplicate a batch that landed.
	send(ctx context.Context, token string, columns []clickhouse.ColumnNameAndType, rows []*row.Row) error
	close() error
}

// Open prepares a connection pool. It does not contact the server, so an
// unreachable warehouse never blocks startup.
func Open(cfg config.ClickHouse, clk clock.Clock, reg prometheus.Registerer) (*ClickHouse, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("clickhouse.url: %w", err)
	}
	tlsConfig, err := tlsConfig(cfg.CAFile)
	if err != nil {
		return nil, err
	}
	creds := credentials{cfg: cfg}
	if _, _, err := creds.read(); err != nil {
		return nil, err
	}
	conn, err := clickhouse.Open(&clickhouse.Options{
		Protocol:      clickhouse.HTTP,
		Addr:          []string{u.Host},
		HttpUrlPath:   u.Path,
		TLS:           tlsConfig,
		TransportFunc: creds.transport,
		Compression:   &clickhouse.Compression{Method: clickhouse.CompressionLZ4},
		Settings: clickhouse.Settings{
			"async_insert":                  1,
			"wait_for_async_insert":         1,
			"distributed_foreground_insert": 1,
			// The server must give up on an attempt when the client does, so
			// an abandoned attempt never races its retry past deduplication.
			"max_execution_time": maxExecutionSeconds(cfg.InsertTimeout),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("open ClickHouse: %w", err)
	}
	table := tableName(cfg)
	return newClickHouse(driverWarehouse{
		conn:   conn,
		table:  table,
		insert: fmt.Sprintf("INSERT INTO %s (%s)", table, strings.Join(row.Columns, ", ")),
	}, cfg, clk, reg), nil
}

func newClickHouse(w warehouse, cfg config.ClickHouse, clk clock.Clock, reg prometheus.Registerer) *ClickHouse {
	return &ClickHouse{
		warehouse: w,
		table:     tableName(cfg),
		cfg:       cfg,
		clock:     clk,
		metrics:   newMetrics(reg),
	}
}

func tableName(cfg config.ClickHouse) string { return cfg.Database + "." + cfg.Table }

// maxExecutionSeconds rounds up to whole seconds, since ClickHouse reads 0
// as no limit.
func maxExecutionSeconds(d time.Duration) int { return int(math.Ceil(d.Seconds())) }

// Write inserts rows as one batch. A retryable failure resends the identical
// batch with the same deduplication token up to the configured number of
// retries. A non-retryable failure wraps pipeline.ErrRejected.
func (c *ClickHouse) Write(ctx context.Context, rows []*row.Row) error {
	token := newToken()
	backoff := initialBackoff
	for attempt := 0; ; attempt++ {
		err := c.attempt(ctx, token, rows)
		switch {
		case err == nil:
			c.metrics.attempts.WithLabelValues(resultOK).Inc()
			c.metrics.lastSuccess.Set(float64(c.clock.Now().Unix()))
			return nil
		case !retryable(err):
			c.metrics.attempts.WithLabelValues(resultFatal).Inc()
			c.columns.Store(nil)
			return fmt.Errorf("%w: %w", pipeline.ErrRejected, err)
		}
		c.metrics.attempts.WithLabelValues(resultRetryable).Inc()
		if attempt == c.cfg.Retries {
			return fmt.Errorf("gave up after %d attempts: %w", attempt+1, err)
		}
		select {
		case <-c.clock.After(backoff):
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		}
		backoff = min(2*backoff, maxBackoff)
	}
}

func (c *ClickHouse) attempt(ctx context.Context, token string, rows []*row.Row) error {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.InsertTimeout)
	defer cancel()
	start := time.Now()
	defer func() { c.metrics.duration.Observe(time.Since(start).Seconds()) }()

	columns, err := c.columnTypes(ctx)
	if err != nil {
		return err
	}
	return c.warehouse.send(ctx, token, columns, rows)
}

// columnTypes returns the table's types for row.Columns. It looks them up
// once, and again after a rejected batch since the schema may have changed.
func (c *ClickHouse) columnTypes(ctx context.Context) ([]clickhouse.ColumnNameAndType, error) {
	if cached := c.columns.Load(); cached != nil {
		return *cached, nil
	}
	types, err := c.warehouse.describe(ctx)
	if err != nil {
		return nil, fmt.Errorf("describe %s: %w", c.table, err)
	}
	columns := make([]clickhouse.ColumnNameAndType, len(row.Columns))
	for i, name := range row.Columns {
		typ, ok := types[name]
		if !ok {
			return nil, fmt.Errorf("column %s is missing in %s", name, c.table)
		}
		columns[i] = clickhouse.ColumnNameAndType{Name: name, Type: typ}
	}
	c.columns.Store(&columns)
	return columns, nil
}

// Close releases the connection pool.
func (c *ClickHouse) Close() error { return c.warehouse.close() }

func newToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func tlsConfig(caFile string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile == "" {
		return cfg, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("clickhouse.ca_file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("clickhouse.ca_file: no certificates in %s", caFile)
	}
	cfg.RootCAs = pool
	return cfg, nil
}
