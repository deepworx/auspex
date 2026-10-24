package e2e

import (
	"net/http"
	"testing"
	"time"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

func TestStreamClosesWithOKAfterJitteredMaxAge(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	stream.SendHTTP(t, batchEntry("/"))
	h.AwaitMetric(t, 1, "auspex_streams_open")

	// The default max age is 5 min ±20%, so the stream survives 3m50s.
	h.Clock.Step(3*time.Minute + 50*time.Second)
	time.Sleep(200 * time.Millisecond)
	m := h.Scrape(t)
	assertEqual(t, "open streams before min age", m.Value("auspex_streams_open"), 1)
	assertEqual(t, "max_age closes before min age", m.Value("auspex_stream_closes_total", "reason", "max_age"), 0)

	h.Clock.Step(2*time.Minute + 20*time.Second)
	h.AwaitMetric(t, 1, "auspex_stream_closes_total", "reason", "max_age")
	if err := stream.Close(); err != nil {
		t.Fatalf("stream closed with %v, want OK", err)
	}
	assertEqual(t, "open streams after max age", h.Metric(t, "auspex_streams_open"), 0)
	h.AwaitCount(t, 1, countRows, h.Cluster)
	h.AssertAccounting(t)
}

func TestLogSourceClosingItsStreamCountsAsLogSourceClose(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	stream.SendHTTP(t, batchEntry("/"))

	if err := stream.Close(); err != nil {
		t.Fatalf("stream closed with %v, want OK", err)
	}

	h.AwaitMetric(t, 1, "auspex_stream_closes_total", "reason", "log_source")
	h.AwaitCount(t, 1, countRows, h.Cluster)
	h.AssertAccounting(t)
}

func TestShutdownClosesStreamsAndInsertsQueuedEntries(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
		cfg.Pipeline.FlushInterval = noInterval
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	stream.SendHTTP(t, batchEntries(3, "/shutdown")...)
	h.AwaitMetric(t, 3, "auspex_entries_in_flight")

	h.Shutdown(t)

	if err := stream.Close(); err != nil {
		t.Fatalf("stream closed with %v, want OK", err)
	}
	assertEqual(t, "rows", h.ClickHouse.Count(t, countRows, h.Cluster), 3)
	m := h.Scrape(t)
	assertEqual(t, "shutdown flushes", m.Value("auspex_flushes_total", "trigger", "shutdown"), 1)
	assertEqual(t, "shutdown closes", m.Value("auspex_stream_closes_total", "reason", "shutdown"), 1)
	assertEqual(t, "open streams", m.Value("auspex_streams_open"), 0)
	assertEqual(t, "in flight", m.Value("auspex_entries_in_flight"), 0)
	assertEqual(t, "dropped", m.Value("auspex_entries_dropped_total"), 0)
	h.AssertAccounting(t)
}

func TestShutdownCountsUndrainedEntriesAsShutdownWithinBudget(t *testing.T) {
	t.Parallel()
	const budget, sent = 2 * time.Second, 5
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
		cfg.Pipeline.FlushRows = 2
		cfg.Pipeline.FlushInterval = noInterval
		cfg.Pipeline.DrainBudget = budget
	}))
	h.PauseClickHouse()
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	stream.SendHTTP(t, batchEntries(sent, "/drain")...)
	h.AwaitMetric(t, sent, "auspex_entries_in_flight")

	h.StartShutdown()

	h.AwaitMetric(t, 1, "auspex_stream_closes_total", "reason", "shutdown")
	if err := stream.Close(); err != nil {
		t.Fatalf("stream closed with %v, want OK", err)
	}
	if code, body := h.AdminGet(t, "/readyz"); code != http.StatusServiceUnavailable {
		t.Errorf("/readyz after streams closed = %d %s, want 503", code, body)
	}
	if took := h.AwaitShutdown(t); took > budget+3*time.Second {
		t.Errorf("shutdown took %s, want about the %s drain budget", took, budget)
	}
	m := h.Scrape(t)
	assertEqual(t, "shutdown drops", m.Value("auspex_entries_dropped_total", "reason", "shutdown"), sent)
	assertEqual(t, "sink_unavailable drops", m.Value("auspex_entries_dropped_total", "reason", "sink_unavailable"), 0)
	assertEqual(t, "inserted", m.Value("auspex_rows_inserted_total"), 0)
	assertEqual(t, "in flight", m.Value("auspex_entries_in_flight"), 0)
	assertEqual(t, "open streams", m.Value("auspex_streams_open"), 0)
	h.AssertAccounting(t)
}
