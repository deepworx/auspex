package ledger_test

import (
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/expfmt"

	"github.com/deepworx/auspex/internal/ledger"
)

func TestCountsFollowTransitions(t *testing.T) {
	l := ledger.New(prometheus.NewRegistry())

	l.Receive(6)
	l.Drop(ledger.Invalid, 1)
	l.Drop(ledger.QueueFull, 1)
	l.Insert(2)
	l.Drop(ledger.SinkRejected, 1)

	want := ledger.Counts{
		Received: 6,
		Inserted: 2,
		Dropped:  map[ledger.Reason]int{ledger.Invalid: 1, ledger.QueueFull: 1, ledger.SinkRejected: 1},
		InFlight: 1,
	}
	if got := l.Counts(); !reflect.DeepEqual(got, want) {
		t.Errorf("Counts() = %+v, want %+v", got, want)
	}
}

func TestExposesEveryReasonFromTheStart(t *testing.T) {
	reg := prometheus.NewRegistry()
	l := ledger.New(reg)
	l.Receive(3)
	l.Insert(1)
	l.Drop(ledger.Shutdown, 1)

	const want = `# HELP auspex_entries_dropped_total Access Log Entries dropped after being received, by reason.
# TYPE auspex_entries_dropped_total counter
auspex_entries_dropped_total{reason="invalid"} 0
auspex_entries_dropped_total{reason="queue_full"} 0
auspex_entries_dropped_total{reason="shutdown"} 1
auspex_entries_dropped_total{reason="sink_rejected"} 0
auspex_entries_dropped_total{reason="sink_unavailable"} 0
# HELP auspex_entries_in_flight Entries queued or held in a batch, neither inserted nor dropped yet.
# TYPE auspex_entries_in_flight gauge
auspex_entries_in_flight 1
# HELP auspex_entries_received_total Access Log Entries received from ALS streams.
# TYPE auspex_entries_received_total counter
auspex_entries_received_total 3
# HELP auspex_rows_inserted_total Rows written to ClickHouse.
# TYPE auspex_rows_inserted_total counter
auspex_rows_inserted_total 1
`
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, f := range families {
		if _, err := expfmt.MetricFamilyToText(&got, f); err != nil {
			t.Fatal(err)
		}
	}
	if got.String() != want {
		t.Errorf("exposition =\n%s\nwant\n%s", got.String(), want)
	}
}

// TestEveryScrapeBalances scrapes while entries move through the ledger
// concurrently: each scrape must satisfy
// received = inserted + dropped + in flight with nothing negative in flight.
func TestEveryScrapeBalances(t *testing.T) {
	reg := prometheus.NewRegistry()
	l := ledger.New(reg)

	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for range 2000 {
				l.Receive(2)
				l.Insert(1)
				l.Drop(ledger.Reason(i), 1)
			}
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	for scraping := true; scraping; {
		select {
		case <-done:
			scraping = false
		default:
		}
		received, inserted, dropped, inFlight := scrape(t, reg)
		if inFlight < 0 || received != inserted+dropped+inFlight {
			t.Fatalf("received %v != inserted %v + dropped %v + in flight %v", received, inserted, dropped, inFlight)
		}
	}
	if got := l.Counts(); got.Received != 16000 || got.InFlight != 0 {
		t.Errorf("after all transitions Counts() = %+v, want 16000 received and none in flight", got)
	}
}

func scrape(t *testing.T, reg prometheus.Gatherer) (received, inserted, dropped, inFlight float64) {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		for _, m := range f.GetMetric() {
			switch f.GetName() {
			case "auspex_entries_received_total":
				received += m.GetCounter().GetValue()
			case "auspex_rows_inserted_total":
				inserted += m.GetCounter().GetValue()
			case "auspex_entries_dropped_total":
				dropped += m.GetCounter().GetValue()
			case "auspex_entries_in_flight":
				inFlight += m.GetGauge().GetValue()
			}
		}
	}
	return received, inserted, dropped, inFlight
}
