package e2e

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

const tombstones = `auspex_kubernetes_cache_objects{resource="pod_tombstones"}`

func createdAt(p *corev1.Pod, created time.Time) *corev1.Pod {
	p.CreationTimestamp = metav1.NewTime(created)
	return p
}

// Tombstone rules are tested in-process; this covers the wiring: the
// informer's delete event reaches the Workload Directory, and Start runs
// its pruner on the service clock.
func TestDeletedPodIsKeptAsTombstoneUntilPruned(t *testing.T) {
	t.Parallel()
	h := harness.New(t,
		harness.WithConfig(func(cfg *config.Config, _ string) { cfg.Kubernetes.TombstoneRetention = 5 * time.Minute }),
		harness.WithKubeObjects(createdAt(pod("shop", "frontend-0", "worker-1", "10.244.1.5"), harness.Epoch.Add(-time.Hour))),
	)

	if err := h.Kubernetes.CoreV1().Pods("shop").Delete(t.Context(), "frontend-0", metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete pod: %v", err)
	}
	awaitMetric(t, h, tombstones, 1)
	longConnection := entry("", "10.244.1.5")
	longConnection.CommonProperties.StartTime = timestamppb.New(harness.Epoch.Add(-30 * time.Minute))
	h.OpenStream(t, harness.Identifier{NodeID: "gw-1"}).SendHTTP(t, longConnection)

	_, upstream, _ := queryWorkloads(t, h)
	assertEqual(t, "upstream_pod", upstream.pod, "frontend-0")
	h.Clock.Step(5 * time.Minute)
	awaitMetric(t, h, tombstones, 0)
}
