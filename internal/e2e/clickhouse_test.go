package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
	"github.com/deepworx/auspex/schema"
)

func TestClickHouseUsernameIsReadFromFile(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, dir string) {
		path := filepath.Join(dir, "username")
		if err := os.WriteFile(path, []byte(harness.Username+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.ClickHouse.Username = "ignored-when-file-is-set"
		cfg.ClickHouse.UsernameFile = path
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gateway-pod-1"})

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.New(harness.Epoch)},
	})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
}

func TestRowsLandInTheConfiguredTable(t *testing.T) {
	t.Parallel()
	const table = "access_logs_test"
	ch := harness.SharedClickHouse(t)
	db := ch.CreateDatabase(t)
	if err := ch.ApplySchema(db); err != nil {
		t.Fatalf("apply schema: %v", err)
	}
	stmts, err := schema.Statements(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range stmts {
		if err := ch.Exec(t.Context(), strings.ReplaceAll(stmt, "access_logs", table)); err != nil {
			t.Fatalf("apply renamed schema: %v", err)
		}
	}
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.ClickHouse.Database = db
		cfg.ClickHouse.Table = table
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gateway-pod-1"})

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.New(harness.Epoch)},
	})

	h.AwaitCount(t, 1, "SELECT count() FROM "+db+"."+table+" WHERE cluster = ?", h.Cluster)
	if got := ch.Count(t, "SELECT count() FROM "+db+".access_logs WHERE cluster = ?", h.Cluster); got != 0 {
		t.Errorf("rows in the default table = %d, want 0", got)
	}
}
