package geoip

import (
	"github.com/prometheus/client_golang/prometheus"

	auspexmetrics "github.com/deepworx/auspex/internal/metrics"
)

type metrics struct {
	lookups        *prometheus.CounterVec
	loaded         *prometheus.GaugeVec
	buildTimestamp *prometheus.GaugeVec
	reloads        *prometheus.CounterVec
}

func newMetrics(reg prometheus.Registerer) metrics {
	m := metrics{
		lookups: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: auspexmetrics.Namespace,
			Name:      "geoip_lookups_total",
			Help:      "Client Address lookups by MMDB and result.",
		}, []string{"database", "result"}),
		loaded: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: auspexmetrics.Namespace,
			Name:      "geoip_database_loaded",
			Help:      "Whether the MMDB is loaded (1) or not (0).",
		}, []string{"database"}),
		buildTimestamp: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: auspexmetrics.Namespace,
			Name:      "geoip_database_build_timestamp_seconds",
			Help:      "Build time of the loaded MMDB from its metadata, 0 if none is loaded.",
		}, []string{"database"}),
		reloads: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: auspexmetrics.Namespace,
			Name:      "geoip_reloads_total",
			Help:      "MMDB load attempts by result.",
		}, []string{"database", "result"}),
	}
	reg.MustRegister(m.lookups, m.loaded, m.buildTimestamp, m.reloads)
	return m
}
