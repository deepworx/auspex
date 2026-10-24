// Package sink writes batches of Enriched Access Logs into ClickHouse over
// HTTP(S) with clickhouse-go.
package sink

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/row"
)

// Table is the fixed name of the Distributed table Auspex inserts into.
const Table = "access_logs"

// ClickHouse inserts batches into <database>.access_logs.
type ClickHouse struct {
	conn   driver.Conn
	insert string
}

// Open prepares a connection pool. It does not contact the server, so an
// unreachable warehouse never blocks startup.
func Open(cfg config.ClickHouse) (*ClickHouse, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("clickhouse.url: %w", err)
	}
	tlsConfig, err := tlsConfig(cfg.CAFile)
	if err != nil {
		return nil, err
	}
	username := cfg.Username
	if cfg.UsernameFile != "" {
		if username, err = readSecret("clickhouse.username_file", cfg.UsernameFile); err != nil {
			return nil, err
		}
	}
	password, err := readSecret("clickhouse.password_file", cfg.PasswordFile)
	if err != nil {
		return nil, err
	}
	conn, err := clickhouse.Open(&clickhouse.Options{
		Protocol:    clickhouse.HTTP,
		Addr:        []string{u.Host},
		HttpUrlPath: u.Path,
		TLS:         tlsConfig,
		Auth:        clickhouse.Auth{Username: username, Password: password},
		Compression: &clickhouse.Compression{Method: clickhouse.CompressionLZ4},
		Settings: clickhouse.Settings{
			"async_insert":                  1,
			"wait_for_async_insert":         1,
			"distributed_foreground_insert": 1,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("open ClickHouse: %w", err)
	}
	return &ClickHouse{
		conn:   conn,
		insert: fmt.Sprintf("INSERT INTO %s.%s (%s)", cfg.Database, Table, strings.Join(row.Columns, ", ")),
	}, nil
}

// Write inserts rows as one batch, naming every column explicitly.
func (c *ClickHouse) Write(ctx context.Context, rows []*row.Row) error {
	batch, err := c.conn.PrepareBatch(ctx, c.insert)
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

// Close releases the connection pool.
func (c *ClickHouse) Close() error { return c.conn.Close() }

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

func readSecret(key, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", key, err)
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}
