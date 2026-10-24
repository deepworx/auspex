package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

func TestRotatedPasswordFileTakesEffectOnNextInsert(t *testing.T) {
	t.Parallel()
	ch := harness.SharedClickHouse(t)
	user := fmt.Sprintf("auspex_rotation_%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = ch.Exec(t.Context(), "DROP USER IF EXISTS "+user) })
	runRecipe(t, ch, recipe(t, "grants", strings.NewReplacer("auspex_writer", user, "<password>", "first-password")))
	var passwordFile string
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, dir string) {
		passwordFile = filepath.Join(dir, "password")
		writeFile(t, passwordFile, "first-password\n")
		cfg.Pipeline.Inserters = 1
		cfg.ClickHouse.Username = user
		cfg.ClickHouse.PasswordFile = passwordFile
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	stream.SendHTTP(t, batchEntries(1, "/before")...)
	h.AwaitCount(t, 1, countRows, h.Cluster)

	if err := ch.Exec(t.Context(), "ALTER USER "+user+" IDENTIFIED WITH sha256_password BY 'second-password'"); err != nil {
		t.Fatalf("rotate password: %v", err)
	}
	writeFile(t, passwordFile, "second-password\n")
	stream.SendHTTP(t, batchEntries(1, "/after")...)

	h.AwaitCount(t, 2, countRows, h.Cluster)
	m := h.Scrape(t)
	assertEqual(t, "dropped", m.Value("auspex_entries_dropped_total"), 0)
	assertEqual(t, "failed attempts", m.Value("auspex_insert_attempts_total", "result", "fatal_error")+
		m.Value("auspex_insert_attempts_total", "result", "retryable_error"), 0)
	h.AssertAccounting(t)
}

// TestRetriedBatchIsDeduplicatedThroughDistributed answers the open question
// of DWX-357: the first attempt lands but its answer is lost, so the sink
// resends the identical batch with the same insert_deduplication_token
// through the Distributed table with async insert.
func TestRetriedBatchIsDeduplicatedThroughDistributed(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
		cfg.Pipeline.FlushRows = 3
		cfg.Pipeline.FlushInterval = noInterval
		cfg.ClickHouse.InsertTimeout = 2 * time.Second
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	stream.SendHTTP(t, batchEntries(3, "/first")...)
	h.AwaitCount(t, 3, countRows, h.Cluster)

	h.HoldClickHouseResponses()
	stream.SendHTTP(t, batchEntries(3, "/retried")...)
	h.AwaitCount(t, 6, countRows, h.Cluster)
	h.AwaitMetric(t, 1, "auspex_insert_attempts_total", "result", "retryable_error")
	h.ReleaseClickHouseResponses()

	h.AwaitMetric(t, 6, "auspex_rows_inserted_total")
	assertEqual(t, "rows after retry", h.ClickHouse.Count(t, countRows, h.Cluster), 6)
	assertEqual(t, "successful attempts", h.Metric(t, "auspex_insert_attempts_total", "result", "ok"), 2)
	h.AssertAccounting(t)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStoppedClickHouseRetriesThenDropsAsUnavailable(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
		cfg.ClickHouse.Retries = 2
	}))
	h.StopClickHouse()
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	stream.SendHTTP(t, batchEntries(2, "/")...)

	h.AwaitMetric(t, 2, "auspex_entries_dropped_total", "reason", "sink_unavailable")
	m := h.Scrape(t)
	assertEqual(t, "retryable attempts", m.Value("auspex_insert_attempts_total", "result", "retryable_error"), 3)
	assertEqual(t, "successful attempts", m.Value("auspex_insert_attempts_total", "result", "ok"), 0)
	assertEqual(t, "attempts timed", m.Value("auspex_insert_duration_seconds"), 3)
	assertEqual(t, "last success", m.Value("auspex_last_insert_success_timestamp_seconds"), 0)
	if code, body := h.AdminGet(t, "/readyz"); code != http.StatusOK {
		t.Errorf("/readyz = %d %s while ClickHouse is stopped, want 200", code, body)
	}
	h.AssertAccounting(t)

	h.StartClickHouse()
	stream.SendHTTP(t, batchEntries(1, "/after")...)

	h.AwaitCount(t, 1, countRows, h.Cluster)
	h.AwaitMetric(t, 1, "auspex_insert_attempts_total", "result", "ok")
	m = h.Scrape(t)
	if last := m.Value("auspex_last_insert_success_timestamp_seconds"); last < float64(harness.Epoch.Unix()) {
		t.Errorf("last success = %v, want at least the clock's start %v", last, harness.Epoch.Unix())
	}
	assertEqual(t, "attempts timed", m.Value("auspex_insert_duration_seconds"), 4)
	h.AssertAccounting(t)
}

func TestSchemaMissingColumnDropsBatchAsRejected(t *testing.T) {
	t.Parallel()
	ch := harness.SharedClickHouse(t)
	db := ch.CreateDatabase(t)
	if err := ch.ApplySchema(db); err != nil {
		t.Fatalf("apply schema: %v", err)
	}
	for _, table := range []string{"access_logs", "access_logs_local"} {
		if err := ch.Exec(t.Context(), "ALTER TABLE "+db+"."+table+" DROP COLUMN tls_ja3"); err != nil {
			t.Fatalf("drop column: %v", err)
		}
	}
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
		cfg.ClickHouse.Database = db
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	stream.SendHTTP(t, batchEntries(3, "/")...)

	h.AwaitMetric(t, 3, "auspex_entries_dropped_total", "reason", "sink_rejected")
	m := h.Scrape(t)
	assertEqual(t, "fatal attempts", m.Value("auspex_insert_attempts_total", "result", "fatal_error"), 1)
	assertEqual(t, "retryable attempts", m.Value("auspex_insert_attempts_total", "result", "retryable_error"), 0)
	assertEqual(t, "unavailable drops", m.Value("auspex_entries_dropped_total", "reason", "sink_unavailable"), 0)
	assertEqual(t, "last success", m.Value("auspex_last_insert_success_timestamp_seconds"), 0)
	h.AssertAccounting(t)
}

func TestShardMissingColumnDropsBatchAsRejected(t *testing.T) {
	t.Parallel()
	ch := harness.SharedClickHouse(t)
	db := ch.CreateDatabase(t)
	if err := ch.ApplySchema(db); err != nil {
		t.Fatalf("apply schema: %v", err)
	}
	if err := ch.Exec(t.Context(), "ALTER TABLE "+db+".access_logs_local DROP COLUMN tls_ja3"); err != nil {
		t.Fatalf("drop column: %v", err)
	}
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
		cfg.ClickHouse.Database = db
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	stream.SendHTTP(t, batchEntries(3, "/")...)

	h.AwaitMetric(t, 3, "auspex_entries_dropped_total", "reason", "sink_rejected")
	m := h.Scrape(t)
	assertEqual(t, "fatal attempts", m.Value("auspex_insert_attempts_total", "result", "fatal_error"), 1)
	assertEqual(t, "retryable attempts", m.Value("auspex_insert_attempts_total", "result", "retryable_error"), 0)
	h.AssertAccounting(t)
}

func TestWrongPasswordRetriesThenDropsAsUnavailable(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, dir string) {
		passwordFile := filepath.Join(dir, "stale-password")
		writeFile(t, passwordFile, "stale-password\n")
		cfg.Pipeline.Inserters = 1
		cfg.ClickHouse.Retries = 1
		cfg.ClickHouse.PasswordFile = passwordFile
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	stream.SendHTTP(t, batchEntries(2, "/")...)

	h.AwaitMetric(t, 2, "auspex_entries_dropped_total", "reason", "sink_unavailable")
	m := h.Scrape(t)
	assertEqual(t, "retryable attempts", m.Value("auspex_insert_attempts_total", "result", "retryable_error"), 2)
	assertEqual(t, "fatal attempts", m.Value("auspex_insert_attempts_total", "result", "fatal_error"), 0)
	assertEqual(t, "rejected drops", m.Value("auspex_entries_dropped_total", "reason", "sink_rejected"), 0)
	h.AssertAccounting(t)
}
