package harness

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

// Metrics is one scrape of /metrics.
type Metrics map[string]*dto.MetricFamily

// Scrape fetches and parses /metrics.
func (h *Harness) Scrape(t testing.TB) Metrics {
	t.Helper()
	if h.stopped.Load() {
		return h.gather(t)
	}
	code, body := h.AdminGet(t, "/metrics")
	if code != 200 {
		t.Fatalf("GET /metrics = %d", code)
	}
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(strings.NewReader(body))
	if err != nil {
		t.Fatalf("parse /metrics: %v", err)
	}
	return families
}

// gather reads the registry directly, for after the admin port has closed.
func (h *Harness) gather(t testing.TB) Metrics {
	t.Helper()
	families, err := h.service.Gatherer().Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	m := Metrics{}
	for _, f := range families {
		m[f.GetName()] = f
	}
	return m
}

// Metric scrapes once and returns Metrics.Value.
func (h *Harness) Metric(t testing.TB, name string, labels ...string) float64 {
	t.Helper()
	return h.Scrape(t).Value(name, labels...)
}

// Value sums every series of the counter or gauge name whose labels match
// the given name/value pairs. For a histogram it sums the sample counts. A
// missing family is 0.
func (m Metrics) Value(name string, labels ...string) float64 {
	if len(labels)%2 != 0 {
		panic(fmt.Sprintf("odd label pairs %v", labels))
	}
	var sum float64
	for _, metric := range m[name].GetMetric() {
		if !hasLabels(metric, labels) {
			continue
		}
		switch {
		case metric.Counter != nil:
			sum += metric.GetCounter().GetValue()
		case metric.Gauge != nil:
			sum += metric.GetGauge().GetValue()
		case metric.Histogram != nil:
			sum += float64(metric.GetHistogram().GetSampleCount())
		}
	}
	return sum
}

func hasLabels(metric *dto.Metric, pairs []string) bool {
	for i := 0; i < len(pairs); i += 2 {
		matches := func(l *dto.LabelPair) bool { return l.GetName() == pairs[i] && l.GetValue() == pairs[i+1] }
		if !slices.ContainsFunc(metric.GetLabel(), matches) {
			return false
		}
	}
	return true
}

// AwaitMetric waits until the metric reaches want, advancing the clock.
func (h *Harness) AwaitMetric(t testing.TB, want float64, name string, labels ...string) {
	t.Helper()
	h.Await(t, func() (bool, string) {
		got := h.Metric(t, name, labels...)
		return got == want, fmt.Sprintf("%s%v = %v, want %v", name, labels, got, want)
	})
}

// AssertAccounting checks that every received entry is inserted, dropped or
// still in flight.
func (h *Harness) AssertAccounting(t testing.TB) {
	t.Helper()
	m := h.Scrape(t)
	received := m.Value("auspex_entries_received_total")
	inserted := m.Value("auspex_rows_inserted_total")
	dropped := m.Value("auspex_entries_dropped_total")
	inFlight := m.Value("auspex_entries_in_flight")
	if received != inserted+dropped+inFlight {
		t.Errorf("received %v != inserted %v + dropped %v + in flight %v", received, inserted, dropped, inFlight)
	}
}
