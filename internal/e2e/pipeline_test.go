package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

// noInterval keeps the interval trigger out of the way of tests that poll
// with the fake clock.
const noInterval = 24 * time.Hour

// batchEntry starts now: rows older than the 14-day TTL vanish once their parts
// merge, and batch tests write several parts.
func batchEntry(path string) *datav3.HTTPAccessLogEntry {
	return &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.Now()},
		Request:          &datav3.HTTPRequestProperties{Path: path},
	}
}

// batchEntries are distinct, so ReplicatedMergeTree's block deduplication never
// discards one of two equal batches.
func batchEntries(n int, path string) []*datav3.HTTPAccessLogEntry {
	out := make([]*datav3.HTTPAccessLogEntry, n)
	for i := range out {
		out[i] = batchEntry(fmt.Sprintf("%s?i=%d", path, i))
	}
	return out
}

const countRows = "SELECT count() FROM auspex.access_logs WHERE cluster = ?"

func TestBatchFlushesOnRowLimit(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
		cfg.Pipeline.FlushRows = 3
		cfg.Pipeline.FlushInterval = noInterval
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	stream.SendHTTP(t, batchEntries(7, "/")...)

	h.AwaitMetric(t, 7, "auspex_entries_received_total")
	h.AwaitCount(t, 6, countRows, h.Cluster)
	h.AwaitMetric(t, 2, "auspex_flushes_total", "trigger", "rows")
	h.AwaitMetric(t, 1, "auspex_entries_in_flight")
	h.AssertAccounting(t)
}

func TestBatchFlushesOnInterval(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	stream.SendHTTP(t, batchEntries(2, "/")...)
	h.AwaitMetric(t, 2, "auspex_entries_received_total")
	h.AwaitMetric(t, 0, "auspex_queue_depth")
	h.Clock.Step(h.Config.Pipeline.FlushInterval)

	h.AwaitCount(t, 2, countRows, h.Cluster)
	m := h.Scrape(t)
	assertEqual(t, "interval flushes", m.Value("auspex_flushes_total", "trigger", "interval"), 1)
	assertEqual(t, "batch rows observed", m.Value("auspex_batch_rows"), 1)
	assertEqual(t, "batch bytes observed", m.Value("auspex_batch_bytes"), 1)
	h.AssertAccounting(t)
}

func TestBatchFlushesOnByteLimit(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Pipeline.Inserters = 1
		cfg.Pipeline.FlushBytes = 4096
		cfg.Pipeline.FlushInterval = noInterval
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	stream.SendHTTP(t, batchEntries(5, "/"+strings.Repeat("x", 3000))...)

	h.AwaitMetric(t, 5, "auspex_entries_received_total")
	h.AwaitCount(t, 4, countRows, h.Cluster)
	h.AwaitMetric(t, 2, "auspex_flushes_total", "trigger", "bytes")
	h.AwaitMetric(t, 1, "auspex_entries_in_flight")
	h.AssertAccounting(t)
}
