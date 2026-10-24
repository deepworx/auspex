package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type podMonitor struct {
	Metadata struct {
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		Selector struct {
			MatchLabels map[string]string `json:"matchLabels"`
		} `json:"selector"`
		PodMetricsEndpoints []struct {
			Port          string `json:"port"`
			Path          string `json:"path"`
			Interval      string `json:"interval"`
			ScrapeTimeout string `json:"scrapeTimeout"`
		} `json:"podMetricsEndpoints"`
	} `json:"spec"`
}

func TestMonitoringIsOffByDefault(t *testing.T) {
	m := render(t, requiredValues)
	for _, key := range []string{"PodMonitor/auspex", "PrometheusRule/auspex"} {
		if m.has(key) {
			t.Errorf("%s rendered by default", key)
		}
	}
	for k := range deployment(t, m).Spec.Template.Annotations {
		if strings.HasPrefix(k, "prometheus.io/") {
			t.Errorf("pod annotation %s rendered by default", k)
		}
	}
}

func TestPodMonitorScrapesTheAdminPort(t *testing.T) {
	m := render(t, requiredValues, `
metrics:
  podMonitor:
    enabled: true
    interval: 15s
    scrapeTimeout: 10s
    labels:
      release: prometheus
`)
	var pm podMonitor
	m.get(t, "PodMonitor/auspex", &pm)

	assertEqual(t, "namespace", pm.Metadata.Namespace, "observability")
	assertEqual(t, "labels.release", pm.Metadata.Labels["release"], "prometheus")
	pod := deployment(t, m).Spec.Template
	for k, v := range pm.Spec.Selector.MatchLabels {
		if pod.Labels[k] != v {
			t.Errorf("selector %s=%s does not select the Auspex pods", k, v)
		}
	}
	if len(pm.Spec.PodMetricsEndpoints) != 1 {
		t.Fatalf("podMetricsEndpoints = %+v, want one", pm.Spec.PodMetricsEndpoints)
	}
	ep := pm.Spec.PodMetricsEndpoints[0]
	assertEqual(t, "port", ep.Port, "admin")
	assertEqual(t, "path", ep.Path, "/metrics")
	assertEqual(t, "interval", ep.Interval, "15s")
	assertEqual(t, "scrapeTimeout", ep.ScrapeTimeout, "10s")
}

func TestScrapeAnnotationsPointAtTheAdminPort(t *testing.T) {
	m := render(t, requiredValues, `
service:
  adminPort: 9100
metrics:
  scrapeAnnotations:
    enabled: true
`)
	annotations := deployment(t, m).Spec.Template.Annotations
	assertEqual(t, "prometheus.io/scrape", annotations["prometheus.io/scrape"], "true")
	assertEqual(t, "prometheus.io/port", annotations["prometheus.io/port"], "9100")
	assertEqual(t, "prometheus.io/path", annotations["prometheus.io/path"], "/metrics")
}

type prometheusRule struct {
	Metadata struct {
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec ruleFile `json:"spec"`
}

type ruleFile struct {
	Groups []ruleGroup `json:"groups"`
}

type ruleGroup struct {
	Name  string `json:"name"`
	Rules []rule `json:"rules"`
}

type rule struct {
	Alert       string            `json:"alert"`
	Expr        string            `json:"expr"`
	For         string            `json:"for,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

const prometheusRuleOn = `
metrics:
  prometheusRule:
    enabled: true
`

const geoipVolumeOn = `
geoip:
  volume:
    persistentVolumeClaim:
      claimName: geoip
`

func renderRules(t *testing.T, values ...string) map[string]rule {
	t.Helper()
	m := render(t, append([]string{requiredValues, prometheusRuleOn}, values...)...)
	var pr prometheusRule
	m.get(t, "PrometheusRule/auspex", &pr)
	rules := map[string]rule{}
	for _, g := range pr.Spec.Groups {
		for _, r := range g.Rules {
			rules[r.Alert] = r
		}
	}
	return rules
}

func TestPrometheusRuleShipsTheDefaultAlerts(t *testing.T) {
	m := render(t, requiredValues, `
metrics:
  prometheusRule:
    enabled: true
    labels:
      release: prometheus
`)
	var pr prometheusRule
	m.get(t, "PrometheusRule/auspex", &pr)
	assertEqual(t, "namespace", pr.Metadata.Namespace, "observability")
	assertEqual(t, "labels.release", pr.Metadata.Labels["release"], "prometheus")

	rules := renderRules(t, `
metrics:
  prometheusRule:
    alertLabels:
      team: platform
`)
	want := map[string]string{
		"AuspexEntriesDropped":              "warning",
		"AuspexSinkRejected":                "critical",
		"AuspexNoRecentInsert":              "critical",
		"AuspexQueueNearlyFull":             "warning",
		"AuspexKubernetesInformerNotSynced": "warning",
	}
	if len(rules) != len(want) {
		t.Errorf("alerts = %v, want %v", keys(rules), keys(want))
	}
	for name, severity := range want {
		r, ok := rules[name]
		if !ok {
			t.Errorf("alert %s missing", name)
			continue
		}
		assertEqual(t, name+" severity", r.Labels["severity"], severity)
		assertEqual(t, name+" team", r.Labels["team"], "platform")
		if r.Annotations["summary"] == "" || r.Annotations["description"] == "" {
			t.Errorf("%s lacks summary or description: %v", name, r.Annotations)
		}
		if strings.Contains(r.Expr, "cluster") {
			t.Errorf("%s assumes a cluster label: %s", name, r.Expr)
		}
	}
}

func TestPrometheusRuleThresholdsComeFromValues(t *testing.T) {
	rules := renderRules(t, geoipVolumeOn, `
metrics:
  prometheusRule:
    rules:
      entriesDropped:
        perSecond: 7
        for: 3m
        severity: info
      noRecentInsert:
        seconds: 600
      queueNearlyFull:
        ratio: 0.65
        for: 2m
      kubernetesInformerNotSynced:
        for: 4m
      geoipDatabaseStale:
        maxAgeDays: 3
        for: 1h
`)
	for _, c := range []struct{ alert, exprPart, forValue string }{
		{"AuspexEntriesDropped", "> 7", "3m"},
		{"AuspexNoRecentInsert", "> 600", ""},
		{"AuspexQueueNearlyFull", "> 0.65", "2m"},
		{"AuspexKubernetesInformerNotSynced", "== 0", "4m"},
		{"AuspexGeoIPDatabaseStale", "> 259200", "1h"},
	} {
		r := rules[c.alert]
		if !strings.Contains(r.Expr, c.exprPart) {
			t.Errorf("%s expr = %q, want it to contain %q", c.alert, r.Expr, c.exprPart)
		}
		assertEqual(t, c.alert+" for", r.For, c.forValue)
	}
	assertEqual(t, "AuspexEntriesDropped severity", rules["AuspexEntriesDropped"].Labels["severity"], "info")
}

func TestPrometheusRuleAlertsCanBeDisabled(t *testing.T) {
	rules := renderRules(t, `
metrics:
  prometheusRule:
    rules:
      sinkRejected:
        enabled: false
      queueNearlyFull:
        enabled: false
`)
	for _, name := range []string{"AuspexSinkRejected", "AuspexQueueNearlyFull"} {
		if _, ok := rules[name]; ok {
			t.Errorf("disabled alert %s rendered", name)
		}
	}
	if _, ok := rules["AuspexEntriesDropped"]; !ok {
		t.Error("AuspexEntriesDropped missing")
	}
}

func TestGeoIPAlertCoversOnlyConfiguredDatabases(t *testing.T) {
	if _, ok := renderRules(t)["AuspexGeoIPDatabaseStale"]; ok {
		t.Error("GeoIP alert rendered without Geo/ASN data configured")
	}

	both := renderRules(t, geoipVolumeOn)["AuspexGeoIPDatabaseStale"].Expr
	if !strings.Contains(both, `database=~"city|asn"`) {
		t.Errorf("expr = %q, want both databases", both)
	}

	cityOnly := renderRules(t, geoipVolumeOn, `
geoip:
  asnFile: ""
`)["AuspexGeoIPDatabaseStale"].Expr
	if !strings.Contains(cityOnly, `database=~"city"`) {
		t.Errorf("expr = %q, want only the city database", cityOnly)
	}
}

func TestPrometheusRulePassesPromtool(t *testing.T) {
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("promtool not installed")
	}
	m := render(t, requiredValues, prometheusRuleOn, geoipVolumeOn)
	var pr prometheusRule
	m.get(t, "PrometheusRule/auspex", &pr)
	data, err := yaml.Marshal(pr.Spec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(promtool, "check", "rules", "--lint-fatal", path).CombinedOutput(); err != nil {
		t.Errorf("promtool check rules: %v\n%s\n%s", err, out, data)
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
