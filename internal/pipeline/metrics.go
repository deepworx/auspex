package pipeline

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/deepworx/auspex/internal/metrics"
)

// pipelineMetrics complete the accounting of metrics.NewReceived:
// received = inserted + dropped + in flight.
type pipelineMetrics struct {
	inserted   prometheus.Counter
	inFlight   prometheus.Gauge
	flushes    *prometheus.CounterVec
	batchRows  prometheus.Histogram
	batchBytes prometheus.Histogram
}

func newMetrics(reg prometheus.Registerer, capacity int, depth func() int) *pipelineMetrics {
	m := &pipelineMetrics{
		inserted: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "rows_inserted_total",
			Help:      "Rows written to ClickHouse.",
		}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: metrics.Namespace,
			Name:      "entries_in_flight",
			Help:      "Entries queued or held in a batch, neither inserted nor dropped yet.",
		}),
		flushes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "flushes_total",
			Help:      "Batch flushes, by trigger.",
		}, []string{"trigger"}),
		batchRows: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: metrics.Namespace,
			Name:      "batch_rows",
			Help:      "Rows per flushed batch.",
			Buckets:   prometheus.ExponentialBuckets(1, 4, 9),
		}),
		batchBytes: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: metrics.Namespace,
			Name:      "batch_bytes",
			Help:      "Estimated encoded bytes per flushed batch, before compression.",
			Buckets:   prometheus.ExponentialBuckets(1<<10, 4, 9),
		}),
	}
	queueDepth := prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: metrics.Namespace,
		Name:      "queue_depth",
		Help:      "Entries waiting in the queue.",
	}, func() float64 { return float64(depth()) })
	queueCapacity := prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: metrics.Namespace,
		Name:      "queue_capacity",
		Help:      "Capacity of the queue in entries.",
	})
	queueCapacity.Set(float64(capacity))

	for _, trigger := range []string{TriggerRows, TriggerBytes, TriggerInterval, TriggerShutdown} {
		m.flushes.WithLabelValues(trigger)
	}
	reg.MustRegister(m.inserted, m.inFlight, m.flushes, m.batchRows, m.batchBytes, queueDepth, queueCapacity)
	return m
}
