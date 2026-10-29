// Package ledger is the Entry Ledger: it follows every Access Log Entry from
// being received until it is inserted or dropped, and exposes the totals.
// In flight is what is received but neither inserted nor dropped yet, so
// received = inserted + dropped + in flight holds in every scrape.
package ledger

import (
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/deepworx/auspex/internal/metrics"
)

// Reason is why an entry was dropped (label reason of
// auspex_entries_dropped_total).
type Reason int

const (
	QueueFull Reason = iota
	SinkUnavailable
	SinkRejected
	Invalid
	Shutdown
	reasonCount
)

var reasonLabels = [reasonCount]string{"queue_full", "sink_unavailable", "sink_rejected", "invalid", "shutdown"}

func (r Reason) String() string { return reasonLabels[r] }

// Ledger counts the life-cycle transitions of Access Log Entries. It is safe
// for concurrent use.
type Ledger struct {
	created  time.Time
	received atomic.Uint64
	inserted atomic.Uint64
	dropped  [reasonCount]atomic.Uint64
}

// New returns an empty Ledger and registers auspex_entries_received_total,
// auspex_rows_inserted_total, auspex_entries_dropped_total (every reason at
// 0) and auspex_entries_in_flight.
func New(reg prometheus.Registerer) *Ledger {
	l := &Ledger{created: time.Now()}
	reg.MustRegister(collector{l})
	return l
}

// Receive records n entries received from Log Sources.
func (l *Ledger) Receive(n int) { l.received.Add(uint64(n)) }

// Insert records n received entries written to the warehouse.
func (l *Ledger) Insert(n int) { l.inserted.Add(uint64(n)) }

// Drop records n received entries lost for reason.
func (l *Ledger) Drop(reason Reason, n int) { l.dropped[reason].Add(uint64(n)) }

// Counts are the totals of a Ledger at one point in time.
type Counts struct {
	Received int
	Inserted int
	// Dropped holds the reasons with at least one drop; nil if none.
	Dropped  map[Reason]int
	InFlight int
}

// Counts returns the current totals.
func (l *Ledger) Counts() Counts {
	// Every entry is received before it is inserted or dropped, so reading
	// the outcomes first keeps InFlight from going negative.
	c := Counts{Inserted: int(l.inserted.Load())}
	for r := range reasonCount {
		if n := int(l.dropped[r].Load()); n > 0 {
			if c.Dropped == nil {
				c.Dropped = map[Reason]int{}
			}
			c.Dropped[r] = n
		}
	}
	c.Received = int(l.received.Load())
	c.InFlight = c.Received - c.Inserted
	for _, n := range c.Dropped {
		c.InFlight -= n
	}
	return c
}

var (
	receivedDesc = prometheus.NewDesc(
		prometheus.BuildFQName(metrics.Namespace, "", "entries_received_total"),
		"Access Log Entries received from ALS streams.", nil, nil)
	insertedDesc = prometheus.NewDesc(
		prometheus.BuildFQName(metrics.Namespace, "", "rows_inserted_total"),
		"Rows written to ClickHouse.", nil, nil)
	droppedDesc = prometheus.NewDesc(
		prometheus.BuildFQName(metrics.Namespace, "", "entries_dropped_total"),
		"Access Log Entries dropped after being received, by reason.", []string{"reason"}, nil)
	inFlightDesc = prometheus.NewDesc(
		prometheus.BuildFQName(metrics.Namespace, "", "entries_in_flight"),
		"Entries queued or held in a batch, neither inserted nor dropped yet.", nil, nil)
)

// collector exposes one Counts per scrape, so the series of a scrape always
// balance.
type collector struct{ ledger *Ledger }

func (collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- receivedDesc
	ch <- insertedDesc
	ch <- droppedDesc
	ch <- inFlightDesc
}

func (c collector) Collect(ch chan<- prometheus.Metric) {
	counts := c.ledger.Counts()
	counter := func(desc *prometheus.Desc, n int, labels ...string) prometheus.Metric {
		return prometheus.MustNewConstMetricWithCreatedTimestamp(desc, prometheus.CounterValue, float64(n), c.ledger.created, labels...)
	}
	ch <- counter(receivedDesc, counts.Received)
	ch <- counter(insertedDesc, counts.Inserted)
	for r := range reasonCount {
		ch <- counter(droppedDesc, counts.Dropped[r], r.String())
	}
	ch <- prometheus.MustNewConstMetric(inFlightDesc, prometheus.GaugeValue, float64(counts.InFlight))
}
