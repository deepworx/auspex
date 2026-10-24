package metrics

import "github.com/prometheus/client_golang/prometheus"

// Drop reasons (label reason of auspex_entries_dropped_total).
const (
	DropQueueFull       = "queue_full"
	DropSinkUnavailable = "sink_unavailable"
	DropSinkRejected    = "sink_rejected"
	DropInvalid         = "invalid"
	DropShutdown        = "shutdown"
)

var dropReasons = []string{DropQueueFull, DropSinkUnavailable, DropSinkRejected, DropInvalid, DropShutdown}

// Dropped counts entries lost after they were received, by reason. It is
// shared by every module that can drop entries.
type Dropped struct {
	counter *prometheus.CounterVec
}

// NewDropped registers auspex_entries_dropped_total with every reason at 0.
func NewDropped(reg prometheus.Registerer) *Dropped {
	counter := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: Namespace,
		Name:      "entries_dropped_total",
		Help:      "Access Log Entries dropped after being received, by reason.",
	}, []string{"reason"})
	for _, reason := range dropReasons {
		counter.WithLabelValues(reason)
	}
	reg.MustRegister(counter)
	return &Dropped{counter: counter}
}

// Add counts n entries dropped for reason.
func (d *Dropped) Add(reason string, n int) {
	d.counter.WithLabelValues(reason).Add(float64(n))
}
