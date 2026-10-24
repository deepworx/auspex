package ingest

import (
	"math/rand/v2"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/deepworx/auspex/internal/metrics"
)

// Stream close reasons (label reason of auspex_stream_closes_total).
const (
	CloseMaxAge    = "max_age"
	CloseShutdown  = "shutdown"
	CloseLogSource = "log_source"
	CloseError     = "error"
)

type streamMetrics struct {
	open   prometheus.Gauge
	closes *prometheus.CounterVec
}

func newStreamMetrics(reg prometheus.Registerer) *streamMetrics {
	m := &streamMetrics{
		open: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: metrics.Namespace,
			Name:      "streams_open",
			Help:      "ALS streams currently open.",
		}),
		closes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "stream_closes_total",
			Help:      "ALS streams ended, by reason.",
		}, []string{"reason"}),
	}
	for _, reason := range []string{CloseMaxAge, CloseShutdown, CloseLogSource, CloseError} {
		m.closes.WithLabelValues(reason)
	}
	reg.MustRegister(m.open, m.closes)
	return m
}

// MaxJitteredAge is the longest a stream lives for maxAge.
func MaxJitteredAge(maxAge time.Duration) time.Duration {
	return maxAge * 6 / 5
}

// jitteredAge spreads maxAge by ±20%, so streams opened together reconnect
// at different times.
func jitteredAge(maxAge time.Duration) time.Duration {
	return time.Duration(float64(maxAge) * (0.8 + 0.4*rand.Float64()))
}
