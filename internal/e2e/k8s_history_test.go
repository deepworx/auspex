package e2e

import (
	"strings"
	"testing"
	"time"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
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

func upstreamEntryAt(start time.Time, upstream string) *datav3.HTTPAccessLogEntry {
	e := entry("", upstream)
	e.CommonProperties.StartTime = timestamppb.New(start)
	return e
}

func upstreamPodsByStart(t *testing.T, h *harness.Harness, rows uint64) string {
	t.Helper()
	h.AwaitCount(t, rows, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	got := h.ClickHouse.QueryStrings(t, `
		SELECT concat(toString(upstream_kind), ' ', upstream_namespace, '/', upstream_pod, ' ', upstream_owner_kind, '/', upstream_owner_name)
		FROM auspex.access_logs WHERE cluster = ? ORDER BY timestamp`, h.Cluster)
	return strings.Join(got, "\n")
}

func deletePod(t *testing.T, h *harness.Harness, namespace, name string) {
	t.Helper()
	if err := h.Kubernetes.CoreV1().Pods(namespace).Delete(t.Context(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete pod %s/%s: %v", namespace, name, err)
	}
}

func TestDeletedPodStopsResolvingAfterTombstoneRetention(t *testing.T) {
	t.Parallel()
	h := harness.New(t,
		harness.WithConfig(func(cfg *config.Config, _ string) {
			cfg.Kubernetes.PodCIDRs = []string{"10.244.0.0/16"}
			cfg.Kubernetes.TombstoneRetention = 5 * time.Minute
		}),
		harness.WithKubeObjects(createdAt(pod("shop", "frontend-0", "worker-1", "10.244.1.5"), harness.Epoch.Add(-time.Hour))),
	)
	longConnection := harness.Epoch.Add(-30 * time.Minute)

	deletePod(t, h, "shop", "frontend-0")
	awaitMetric(t, h, tombstones, 1)
	h.OpenStream(t, harness.Identifier{NodeID: "gw-1"}).SendHTTP(t, upstreamEntryAt(longConnection, "10.244.1.5"))
	upstreamPodsByStart(t, h, 1)
	h.Clock.Step(5 * time.Minute)
	awaitMetric(t, h, tombstones, 0)
	h.OpenStream(t, harness.Identifier{NodeID: "gw-1"}).SendHTTP(t, upstreamEntryAt(longConnection.Add(time.Second), "10.244.1.5"))

	assertEqual(t, "upstream workloads", upstreamPodsByStart(t, h, 2), strings.Join([]string{
		"pod shop/frontend-0 /",
		"unresolved / /",
	}, "\n"))
}
