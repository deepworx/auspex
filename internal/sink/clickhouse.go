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
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/pipeline"
	"github.com/deepworx/auspex/internal/row"
)

// Table is the fixed name of the Distributed table Auspex inserts into.
const Table = "access_logs"

// Backoff between attempts doubles from initialBackoff up to maxBackoff.
const (
	initialBackoff = time.Second
	maxBackoff     = 30 * time.Second
)

// ClickHouse inserts batches into <database>.access_logs.
type ClickHouse struct {
	conn   driver.Conn
	table  string
	insert string
	// columns caches the names and types of row.Columns, so an insert is a
	// single request instead of a DESCRIBE plus the insert.
	columns atomic.Pointer[[]clickhouse.ColumnNameAndType]
	cfg     config.ClickHouse
	clock   clock.Clock
	metrics *sinkMetrics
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
		},
	})
	if err != nil {
		return nil, fmt.Errorf("open ClickHouse: %w", err)
	}
	table := cfg.Database + "." + Table
	return &ClickHouse{
		conn:    conn,
		table:   table,
		insert:  fmt.Sprintf("INSERT INTO %s (%s)", table, strings.Join(row.Columns, ", ")),
		cfg:     cfg,
		clock:   clk,
		metrics: newMetrics(reg),
	}, nil
}

// Write inserts rows as one batch. A retryable failure resends the identical
// batch with the same deduplication token up to the configured number of
// retries. A non-retryable failure wraps pipeline.ErrRejected.
func (c *ClickHouse) Write(ctx context.Context, rows []*row.Row) error {
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"insert_deduplication_token": newToken(),
	}))
	backoff := initialBackoff
	for attempt := 0; ; attempt++ {
		err := c.attempt(ctx, rows)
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

func (c *ClickHouse) attempt(ctx context.Context, rows []*row.Row) error {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.InsertTimeout)
	defer cancel()
	start := time.Now()
	defer func() { c.metrics.duration.Observe(time.Since(start).Seconds()) }()

	columns, err := c.columnTypes(ctx)
	if err != nil {
		return err
	}
	batch, err := c.conn.PrepareBatch(clickhouse.Context(ctx, clickhouse.WithColumnNamesAndTypes(columns)), c.insert)
	if err != nil {
		return fmt.Errorf("prepare batch: %w", err)
	}
	for _, r := range rows {
		if err := batch.AppendStruct(r); err != nil {
			return errors.Join(fmt.Errorf("append row: %w", err), batch.Abort())
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("send batch: %w", err)
	}
	return nil
}

// columnTypes returns the table's types for row.Columns. It looks them up
// once, and again after a rejected batch since the schema may have changed.
func (c *ClickHouse) columnTypes(ctx context.Context) ([]clickhouse.ColumnNameAndType, error) {
	if cached := c.columns.Load(); cached != nil {
		return *cached, nil
	}
	rows, err := c.conn.Query(ctx, "DESCRIBE TABLE "+c.table)
	if err != nil {
		return nil, fmt.Errorf("describe %s: %w", c.table, err)
	}
	defer rows.Close()
	types := map[string]string{}
	fields := make([]string, len(rows.Columns()))
	dest := make([]any, len(fields))
	for i := range fields {
		dest[i] = &fields[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("describe %s: %w", c.table, err)
		}
		types[fields[0]] = fields[1]
	}
	if err := rows.Err(); err != nil {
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
func (c *ClickHouse) Close() error { return c.conn.Close() }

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
