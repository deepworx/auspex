// Package metrics builds the Prometheus registry every module registers its
// auspex_ metrics into. Each module owns its metric definitions; this package
// only provides the registry and the process-wide collectors.
package metrics

import (
	"runtime"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

// Namespace prefixes every Auspex metric.
const Namespace = "auspex"

// Build identifies the running binary. Set via -ldflags at build time.
var (
	Version  = "dev"
	Revision = "unknown"
)

// NewRegistry returns a registry with the Go and process collectors and
// auspex_build_info.
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: Namespace,
		Name:      "build_info",
		Help:      "Build information of the running Auspex binary; always 1.",
	}, []string{"version", "revision", "goversion"})
	buildInfo.WithLabelValues(Version, Revision, runtime.Version()).Set(1)

	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		buildInfo,
	)
	return reg
}
