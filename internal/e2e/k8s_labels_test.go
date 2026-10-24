package e2e

import (
	"testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

type roleLabels struct{ pod, namespace map[string]string }

func queryLabels(t *testing.T, h *harness.Harness) (downstream, upstream, gateway roleLabels) {
	t.Helper()
	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	h.ClickHouse.QueryRow(t, `
		SELECT downstream_pod_labels, downstream_namespace_labels,
		       upstream_pod_labels, upstream_namespace_labels,
		       gateway_pod_labels, gateway_namespace_labels
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&downstream.pod, &downstream.namespace,
		&upstream.pod, &upstream.namespace,
		&gateway.pod, &gateway.namespace)
	return downstream, upstream, gateway
}

func labelled[T interface{ SetLabels(map[string]string) }](obj T, labels map[string]string) T {
	obj.SetLabels(labels)
	return obj
}

func labelledWorkloads() harness.Option {
	return harness.WithKubeObjects(
		labelled(namespace("shop"), map[string]string{"tier": "prod", "kubernetes.io/metadata.name": "shop"}),
		labelled(namespace("payments"), map[string]string{"tier": "pci", "kubernetes.io/metadata.name": "payments"}),
		labelled(namespace("envoy-gateway-system"), map[string]string{"tier": "edge"}),
		labelled(pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.5"),
			map[string]string{"app.kubernetes.io/name": "frontend", "team": "shop", "pod-template-hash": "7d9c"}),
		labelled(pod("payments", "api-5f6b-xyz12", "worker-2", "10.244.2.9"),
			map[string]string{"app.kubernetes.io/name": "api", "pod-template-hash": "5f6b"}),
		labelled(pod("envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1", "127.0.0.1"),
			map[string]string{"app.kubernetes.io/name": "envoy", "team": "platform"}),
	)
}

func TestOnlyAllowlistedLabelsAreRecorded(t *testing.T) {
	t.Parallel()
	h := harness.New(t, labelledWorkloads(), harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Kubernetes.PodLabels = []string{"app.kubernetes.io/name", "team"}
		cfg.Kubernetes.NamespaceLabels = []string{"tier"}
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "envoy-default-6f7d9c-abcde"})

	stream.SendHTTP(t, entry("10.244.1.5", "10.244.2.9"))

	downstream, upstream, gateway := queryLabels(t, h)
	assertDeepEqual(t, "downstream_pod_labels", downstream.pod, map[string]string{"app.kubernetes.io/name": "frontend", "team": "shop"})
	assertDeepEqual(t, "downstream_namespace_labels", downstream.namespace, map[string]string{"tier": "prod"})
	assertDeepEqual(t, "upstream_pod_labels", upstream.pod, map[string]string{"app.kubernetes.io/name": "api"})
	assertDeepEqual(t, "upstream_namespace_labels", upstream.namespace, map[string]string{"tier": "pci"})
	assertDeepEqual(t, "gateway_pod_labels", gateway.pod, map[string]string{"app.kubernetes.io/name": "envoy", "team": "platform"})
	assertDeepEqual(t, "gateway_namespace_labels", gateway.namespace, map[string]string{"tier": "edge"})
}

func TestLabelMapsAreEmptyWithoutAllowlists(t *testing.T) {
	t.Parallel()
	h := harness.New(t, labelledWorkloads())
	stream := h.OpenStream(t, harness.Identifier{NodeID: "envoy-default-6f7d9c-abcde"})

	stream.SendHTTP(t, entry("10.244.1.5", "10.244.2.9"))

	empty := map[string]string{}
	downstream, upstream, gateway := queryLabels(t, h)
	for field, got := range map[string]map[string]string{
		"downstream_pod_labels": downstream.pod, "downstream_namespace_labels": downstream.namespace,
		"upstream_pod_labels": upstream.pod, "upstream_namespace_labels": upstream.namespace,
		"gateway_pod_labels": gateway.pod, "gateway_namespace_labels": gateway.namespace,
	} {
		assertDeepEqual(t, field, got, empty)
	}
}
