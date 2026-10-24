package sink

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/deepworx/auspex/internal/metrics"
)

// Insert attempt results (label result of auspex_insert_attempts_total).
const (
	resultOK        = "ok"
	resultRetryable = "retryable_error"
	resultFatal     = "fatal_error"
)

type sinkMetrics struct {
	attempts    *prometheus.CounterVec
	duration    prometheus.Histogram
	lastSuccess prometheus.Gauge
}

func newMetrics(reg prometheus.Registerer) *sinkMetrics {
	m := &sinkMetrics{
		attempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "insert_attempts_total",
			Help:      "Insert attempts against ClickHouse, by result.",
		}, []string{"result"}),
		duration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: metrics.Namespace,
			Name:      "insert_duration_seconds",
			Help:      "Duration of each insert attempt.",
			Buckets:   []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30},
		}),
		lastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: metrics.Namespace,
			Name:      "last_insert_success_timestamp_seconds",
			Help:      "Unix time of the last successful insert; 0 before the first.",
		}),
	}
	for _, result := range []string{resultOK, resultRetryable, resultFatal} {
		m.attempts.WithLabelValues(result)
	}
	reg.MustRegister(m.attempts, m.duration, m.lastSuccess)
	return m
}
