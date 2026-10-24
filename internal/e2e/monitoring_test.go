package e2e

import (
	"os/exec"
	"regexp"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/deepworx/auspex/internal/harness"
)

var metricName = regexp.MustCompile(`\bauspex_[a-z_]+\b`)

func TestPrometheusRuleReferencesOnlyExposedMetrics(t *testing.T) {
	t.Parallel()
	exprs := chartAlertExprs(t)
	h := harness.New(t, withGeoIP(cityTestDB, asnTestDB))
	exposed := h.Scrape(t)

	for alert, expr := range exprs {
		names := metricName.FindAllString(expr, -1)
		if len(names) == 0 {
			t.Errorf("%s references no Auspex metric: %s", alert, expr)
		}
		for _, name := range names {
			if _, ok := exposed[name]; !ok {
				t.Errorf("%s references %s, which /metrics does not expose", alert, name)
			}
		}
	}
}

// chartAlertExprs renders the chart's PrometheusRule with every alert
// enabled and returns the expression of each alert.
func chartAlertExprs(t *testing.T) map[string]string {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm not installed")
	}
	out, err := exec.Command(helm, "template", "auspex", "../../charts/auspex",
		"--show-only", "templates/prometheusrule.yaml",
		"--set", "config.cluster=test",
		"--set", "config.clickhouse.url=https://clickhouse.example.com:8443",
		"--set", "clickhouse.existingSecret=auspex-clickhouse",
		"--set", "geoip.volume.emptyDir.medium=Memory",
		"--set", "metrics.prometheusRule.enabled=true",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, out)
	}
	var rule struct {
		Spec struct {
			Groups []struct {
				Rules []struct {
					Alert string `json:"alert"`
					Expr  string `json:"expr"`
				} `json:"rules"`
			} `json:"groups"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(out, &rule); err != nil {
		t.Fatalf("decode PrometheusRule: %v\n%s", err, out)
	}
	exprs := map[string]string{}
	for _, g := range rule.Spec.Groups {
		for _, r := range g.Rules {
			exprs[r.Alert] = r.Expr
		}
	}
	if len(exprs) < 6 {
		t.Fatalf("rendered alerts = %v, want all six", exprs)
	}
	return exprs
}
