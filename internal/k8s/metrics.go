package k8s

import (
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/tools/cache"

	"github.com/deepworx/auspex/internal/metrics"
)

// Workload roles (label role).
const (
	RoleDownstream = "downstream"
	RoleUpstream   = "upstream"
	RoleGateway    = "gateway"
)

const subsystem = "kubernetes"

func newResolutions(reg prometheus.Registerer) *prometheus.CounterVec {
	resolutions := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metrics.Namespace,
		Subsystem: subsystem,
		Name:      "resolutions_total",
		Help:      "Workload resolutions of enriched rows by role and resulting kind.",
	}, []string{"role", "kind"})
	reg.MustRegister(resolutions)
	return resolutions
}

func registerInformers(reg prometheus.Registerer, byResource map[string]cache.SharedIndexInformer) {
	for resource, informer := range byResource {
		labels := prometheus.Labels{"resource": resource}
		reg.MustRegister(
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Namespace:   metrics.Namespace,
				Subsystem:   subsystem,
				Name:        "informer_synced",
				Help:        "1 once the informer has completed its initial list, else 0.",
				ConstLabels: labels,
			}, func() float64 {
				if informer.HasSynced() {
					return 1
				}
				return 0
			}),
			cacheObjects(resource, func() int { return len(informer.GetStore().ListKeys()) }),
		)
	}
}

func registerTombstones(reg prometheus.Registerer, d *Directory) {
	reg.MustRegister(cacheObjects("pod_tombstones", d.history.tombstones))
}

func cacheObjects(resource string, count func() int) prometheus.GaugeFunc {
	return prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace:   metrics.Namespace,
		Subsystem:   subsystem,
		Name:        "cache_objects",
		Help:        "Objects held in the informer cache.",
		ConstLabels: prometheus.Labels{"resource": resource},
	}, func() float64 { return float64(count()) })
}
