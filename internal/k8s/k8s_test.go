package k8s_test

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/k8s"
	"github.com/deepworx/auspex/internal/row"
)

// A stream without a peer IP (e.g. a non-TCP transport) and without node.id
// has no Gateway Workload address.
func TestGatewayWithoutPeerOrNodeIDIsNone(t *testing.T) {
	t.Parallel()
	e := k8s.New(fake.NewClientset(), config.Default().Kubernetes, clock.RealClock{}, prometheus.NewRegistry())
	e.Start(t.Context())
	deadline := time.Now().Add(10 * time.Second)
	for !e.Synced() {
		if time.Now().After(deadline) {
			t.Fatal("informers did not sync")
		}
		time.Sleep(10 * time.Millisecond)
	}

	r := row.New()
	e.ForStream(enrich.Stream{}).Enrich(&r)

	if r.GatewayKind != row.KindNone {
		t.Errorf("gateway_kind = %q, want %q", r.GatewayKind, row.KindNone)
	}
}
