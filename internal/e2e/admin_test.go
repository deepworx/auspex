package e2e

import (
	"strings"
	"testing"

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
