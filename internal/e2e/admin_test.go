package e2e

import (
	"net/http"
	"strings"
	"testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

func TestAdminEndpointsRespond(t *testing.T) {
	t.Parallel()
	h := harness.New(t)

	for _, path := range []string{"/healthz", "/readyz"} {
		if code, _ := h.AdminGet(t, path); code != 200 {
			t.Errorf("GET %s = %d, want 200", path, code)
		}
	}

	code, body := h.AdminGet(t, "/metrics")
	if code != 200 {
		t.Fatalf("GET /metrics = %d, want 200", code)
	}
	for _, metric := range []string{"auspex_build_info{", "go_goroutines ", "process_"} {
		if !strings.Contains(body, metric) {
			t.Errorf("/metrics lacks %q", metric)
		}
	}
}

func TestReadyOnlyOnceKubernetesInformersSynced(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	h := harness.New(t,
		harness.WithKubeSyncGate(gate),
		harness.WithConfig(func(cfg *config.Config, _ string) { cfg.ClickHouse.URL = "https://127.0.0.1:1" }),
	)

	if code, _ := h.AdminGet(t, "/readyz"); code != http.StatusServiceUnavailable {
		t.Errorf("GET /readyz before sync = %d, want 503", code)
	}

	close(gate)
	h.AwaitReady(t)
}
