package pipeline

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/deepworx/auspex/internal/metrics"
)

// pipelineMetrics account for every entry: received equals inserted plus
// dropped plus in flight.
type pipelineMetrics struct {
	received  prometheus.Counter
	inserted  prometheus.Counter
	dropped   *prometheus.CounterVec
	inFlight  prometheus.Gauge
	flushes   *prometheus.CounterVec
	batchRows prometheus.Histogram
}

func newMetrics(reg prometheus.Registerer, capacity int, depth func() int) *pipelineMetrics {
	m := &pipelineMetrics{
		received: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "entries_received_total",
			Help:      "Entries handed to the pipeline.",
		}),
		inserted: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "rows_inserted_total",
			Help:      "Rows written to ClickHouse.",
		}),
		dropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "entries_dropped_total",
			Help:      "Entries dropped, by reason.",
		}, []string{"reason"}),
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

	m.dropped.WithLabelValues(ReasonQueueFull)
	m.dropped.WithLabelValues(ReasonSinkUnavailable)
	for _, trigger := range []string{TriggerRows, TriggerBytes, TriggerInterval, TriggerShutdown} {
		m.flushes.WithLabelValues(trigger)
	}
	reg.MustRegister(m.received, m.inserted, m.dropped, m.inFlight, m.flushes, m.batchRows, queueDepth, queueCapacity)
	return m
}
