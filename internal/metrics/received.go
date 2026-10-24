package metrics

import "github.com/prometheus/client_golang/prometheus"

// NewReceived registers auspex_entries_received_total. Every received entry
// is eventually inserted or dropped:
// received = inserted + dropped + in flight.
func NewReceived(reg prometheus.Registerer) prometheus.Counter {
	counter := prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: Namespace,
		Name:      "entries_received_total",
		Help:      "Access Log Entries received from ALS streams.",
	})
	reg.MustRegister(counter)
	return counter
}
