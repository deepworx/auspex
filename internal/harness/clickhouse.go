package harness

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/deepworx/auspex/schema"
)

// ClickHouseImage is the server version the harness tests against.
const ClickHouseImage = "clickhouse/clickhouse-server:26.10.2.103"

const httpsPort = "8443/tcp"

// serverConfig turns the stock image into a single-node "cluster": embedded
// Keeper for the Replicated database, a single-shard `default` cluster for
// the Distributed table, and the HTTPS interface.
const serverConfig = `<clickhouse>
    <https_port>8443</https_port>
    <openSSL>
        <server>
            <certificateFile>/etc/clickhouse-server/certs/server.crt</certificateFile>
            <privateKeyFile>/etc/clickhouse-server/certs/server.key</privateKeyFile>
            <verificationMode>none</verificationMode>
            <loadDefaultCAFile>false</loadDefaultCAFile>
        </server>
    </openSSL>
    <keeper_server>
        <tcp_port>9181</tcp_port>
        <server_id>1</server_id>
        <log_storage_path>/var/lib/clickhouse/coordination/log</log_storage_path>
        <snapshot_storage_path>/var/lib/clickhouse/coordination/snapshots</snapshot_storage_path>
        <raft_configuration>
            <server><id>1</id><hostname>localhost</hostname><port>9234</port></server>
        </raft_configuration>
    </keeper_server>
    <zookeeper>
        <node><host>localhost</host><port>9181</port></node>
    </zookeeper>
    <macros>
        <shard>1</shard>
        <replica>replica-1</replica>
    </macros>
    <remote_servers replace="true">
        <default>
            <shard>
                <internal_replication>true</internal_replication>
                <replica><host>localhost</host><port>9000</port></replica>
            </shard>
        </default>
    </remote_servers>
</clickhouse>
`

const usersConfig = `<clickhouse>
    <users>
        <auspex>
            <password>auspex-test-password</password>
            <networks><ip>::/0</ip></networks>
            <profile>default</profile>
            <quota>default</quota>
            <access_management>1</access_management>
        </auspex>
    </users>
</clickhouse>
`

// Username and Password authenticate against the container. clickhouse-go
// switches to TLS client-certificate auth when the password is empty, so the
// harness never uses the password-less default user over HTTPS.
const (
	Username = "auspex"
	Password = "auspex-test-password"
)

// ClickHouse is a running ClickHouse container reachable over HTTPS.
type ClickHouse struct {
	// URL is the HTTPS endpoint, suitable for clickhouse.url.
	URL string
	// CAFile is the PEM CA that signed the server certificate, suitable
	// for clickhouse.ca_file.
	CAFile string
	// PasswordFile holds Password, suitable for clickhouse.password_file.
	PasswordFile string

	container testcontainers.Container
	conn      driver.Conn
	dbSeq     atomic.Int64
}

// StartClickHouse starts a container, waits until the HTTPS interface and
// Keeper accept work, and connects to it.
func StartClickHouse(ctx context.Context, dir string) (*ClickHouse, error) {
	certs, err := WriteCerts(dir)
	if err != nil {
		return nil, err
	}
	configFile := filepath.Join(dir, "auspex-test.xml")
	if err := os.WriteFile(configFile, []byte(serverConfig), 0o644); err != nil {
		return nil, err
	}
	usersFile := filepath.Join(dir, "auspex-test-users.xml")
	if err := os.WriteFile(usersFile, []byte(usersConfig), 0o644); err != nil {
		return nil, err
	}

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        ClickHouseImage,
			ExposedPorts: []string{httpsPort},
			Env:          map[string]string{"CLICKHOUSE_SKIP_USER_SETUP": "1"},
			Files: []testcontainers.ContainerFile{
				{HostFilePath: configFile, ContainerFilePath: "/etc/clickhouse-server/config.d/auspex-test.xml", FileMode: 0o644},
				{HostFilePath: usersFile, ContainerFilePath: "/etc/clickhouse-server/users.d/auspex-test.xml", FileMode: 0o644},
				{HostFilePath: certs.CertFile, ContainerFilePath: "/etc/clickhouse-server/certs/server.crt", FileMode: 0o644},
				{HostFilePath: certs.KeyFile, ContainerFilePath: "/etc/clickhouse-server/certs/server.key", FileMode: 0o644},
			},
			WaitingFor: wait.ForListeningPort(httpsPort).WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return nil, fmt.Errorf("start ClickHouse container: %w", err)
	}
	passwordFile := filepath.Join(dir, "clickhouse-password")
	if err := os.WriteFile(passwordFile, []byte(Password+"\n"), 0o600); err != nil {
		return nil, err
	}
	ch := &ClickHouse{CAFile: certs.CAFile, PasswordFile: passwordFile, container: container}

	port, err := container.MappedPort(ctx, httpsPort)
	if err != nil {
		return nil, ch.failStart(ctx, err)
	}
	addr := fmt.Sprintf("localhost:%s", port.Port())
	ch.URL = "https://" + addr

	pool := x509.NewCertPool()
	caPEM, err := os.ReadFile(certs.CAFile)
	if err != nil {
		return nil, ch.failStart(ctx, err)
	}
	pool.AppendCertsFromPEM(caPEM)
	ch.conn, err = clickhouse.Open(&clickhouse.Options{
		Protocol: clickhouse.HTTP,
		Addr:     []string{addr},
		TLS:      &tls.Config{RootCAs: pool},
		Auth:     clickhouse.Auth{Username: Username, Password: Password},
	})
	if err != nil {
		return nil, ch.failStart(ctx, err)
	}
	if err := ch.awaitKeeper(ctx); err != nil {
		return nil, ch.failStart(ctx, err)
	}
	return ch, nil
}

func (c *ClickHouse) failStart(ctx context.Context, err error) error {
	_ = c.Terminate(ctx)
	return err
}

// awaitKeeper waits until the embedded Keeper answers, which is when
// Replicated databases can be created.
func (c *ClickHouse) awaitKeeper(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		var n uint64
		err := c.conn.QueryRow(ctx, "SELECT count() FROM system.zookeeper WHERE path = '/'").Scan(&n)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("keeper not ready: %w", err)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Terminate stops and removes the container.
func (c *ClickHouse) Terminate(ctx context.Context) error {
	if c.conn != nil {
		_ = c.conn.Close()
	}
	return c.container.Terminate(ctx)
}

// Exec runs a statement outside any test, e.g. from Main.
func (c *ClickHouse) Exec(ctx context.Context, query string, args ...any) error {
	return c.conn.Exec(ctx, query, args...)
}

// CreateReplicatedDatabase creates an empty Replicated database.
func (c *ClickHouse) CreateReplicatedDatabase(ctx context.Context, name string) error {
	return c.conn.Exec(ctx, fmt.Sprintf(
		"CREATE DATABASE %s ENGINE = Replicated('/clickhouse/databases/%s', '{shard}', '{replica}')", name, name))
}

// CreateDatabase creates a fresh, uniquely named Replicated database that is
// dropped when the test ends.
func (c *ClickHouse) CreateDatabase(t testing.TB) string {
	t.Helper()
	name := fmt.Sprintf("auspex_test_%d_%d", time.Now().UnixNano(), c.dbSeq.Add(1))
	if err := c.CreateReplicatedDatabase(t.Context(), name); err != nil {
		t.Fatalf("create database %s: %v", name, err)
	}
	t.Cleanup(func() {
		_ = c.conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" SYNC")
	})
	return name
}

// ApplySchema applies the shipped schema files to database, the way a
// warehouse operator would.
func (c *ClickHouse) ApplySchema(database string) error {
	return c.ApplySchemaAs(database, "access_logs")
}

// ApplySchemaAs applies the shipped schema files to database with every
// access_logs replaced by table, as the warehouse guide tells operators to do
// for another table name.
func (c *ClickHouse) ApplySchemaAs(database, table string) error {
	stmts, err := schema.Statements(database)
	if err != nil {
		return err
	}
	for _, stmt := range stmts {
		stmt = strings.ReplaceAll(stmt, "access_logs", table)
		if err := c.conn.Exec(context.Background(), stmt); err != nil {
			return fmt.Errorf("%w\nin statement:\n%s", err, firstLine(stmt))
		}
	}
	return nil
}

// QueryRow runs a query expected to return one row and scans it into dest.
func (c *ClickHouse) QueryRow(t testing.TB, query string, args []any, dest ...any) {
	t.Helper()
	if err := c.conn.QueryRow(t.Context(), query, args...).Scan(dest...); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
}

// QueryStrings returns the first column of every row as strings.
func (c *ClickHouse) QueryStrings(t testing.TB, query string, args ...any) []string {
	t.Helper()
	rows, err := c.conn.Query(t.Context(), query, args...)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan %q: %v", query, err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return out
}

// Count returns the number of rows matching query, which must select a count.
func (c *ClickHouse) Count(t testing.TB, query string, args ...any) uint64 {
	t.Helper()
	var n uint64
	c.QueryRow(t, query, args, &n)
	return n
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
