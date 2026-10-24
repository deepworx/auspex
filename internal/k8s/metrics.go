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

func newResolutions() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metrics.Namespace,
		Subsystem: subsystem,
		Name:      "resolutions_total",
		Help:      "Workload resolutions of enriched rows by role and resulting kind.",
	}, []string{"role", "kind"})
}

func (e *Enricher) register(reg prometheus.Registerer) {
	reg.MustRegister(e.resolutions)
	for resource, informer := range map[string]cache.SharedIndexInformer{
		"pods":        e.pods,
		"nodes":       e.nodes,
		"namespaces":  e.namespaces,
		"replicasets": e.replicaSets,
		"jobs":        e.jobs,
	} {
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
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{
				Namespace:   metrics.Namespace,
				Subsystem:   subsystem,
				Name:        "cache_objects",
				Help:        "Objects held in the informer cache.",
				ConstLabels: labels,
			}, func() float64 { return float64(len(informer.GetStore().ListKeys())) }),
		)
	}
	reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace:   metrics.Namespace,
		Subsystem:   subsystem,
		Name:        "cache_objects",
		Help:        "Objects held in the informer cache.",
		ConstLabels: prometheus.Labels{"resource": "pod_tombstones"},
	}, func() float64 { return float64(e.history.tombstones()) }))
}
