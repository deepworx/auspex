package e2e

import (
	"testing"

	"github.com/deepworx/auspex/internal/harness"
)

func TestSchemaAppliesToFreshReplicatedDatabase(t *testing.T) {
	t.Parallel()
	ch := harness.SharedClickHouse(t)
	db := ch.CreateDatabase(t)

	if err := ch.ApplySchema(db); err != nil {
		t.Fatalf("apply schema: %v", err)
	}

	engines := ch.QueryStrings(t, "SELECT concat(name, ':', engine) FROM system.tables WHERE database = ? ORDER BY name", db)
	want := []string{"access_logs:Distributed", "access_logs_local:ReplicatedMergeTree"}
	if len(engines) != len(want) || engines[0] != want[0] || engines[1] != want[1] {
		t.Fatalf("tables = %v, want %v", engines, want)
	}
}
