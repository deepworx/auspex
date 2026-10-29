package e2e

import (
	"strings"
	"testing"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/timestamppb"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

// Resolution rules are tested in-process against the Workload Directory
// (internal/k8s); these tests cover what only the running service shows.

func pod(namespace, name, node string, ips ...string) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(namespace + "/" + name)},
		Spec:       corev1.PodSpec{NodeName: node},
	}
	for _, ip := range ips {
		p.Status.PodIPs = append(p.Status.PodIPs, corev1.PodIP{IP: ip})
	}
	if len(ips) > 0 {
		p.Status.PodIP = ips[0]
	}
	return p
}

func node(name string, addresses ...string) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
	for _, a := range addresses {
		n.Status.Addresses = append(n.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: a})
	}
	return n
}

func namespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func replicaSet(namespace, name string) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

func controller(apiVersion, kind, name string) []metav1.OwnerReference {
	return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: name, Controller: new(true)}}
}

func owned[T interface{ SetOwnerReferences([]metav1.OwnerReference) }](obj T, owners []metav1.OwnerReference) T {
	obj.SetOwnerReferences(owners)
	return obj
}

func labelled[T interface{ SetLabels(map[string]string) }](obj T, labels map[string]string) T {
	obj.SetLabels(labels)
	return obj
}

func entry(peer, upstream string) *datav3.HTTPAccessLogEntry {
	c := &datav3.AccessLogCommon{StartTime: timestamppb.New(harness.Epoch)}
	if peer != "" {
		c.DownstreamDirectRemoteAddress = harness.SocketAddress(peer, 40000)
		c.DownstreamRemoteAddress = harness.SocketAddress(peer, 40000)
	}
	if upstream != "" {
		c.UpstreamRemoteAddress = harness.SocketAddress(upstream, 8080)
	}
	return &datav3.HTTPAccessLogEntry{CommonProperties: c}
}

type workload struct {
	kind, namespace, pod, node, ownerKind, ownerName string
	podLabels, namespaceLabels                       map[string]string
}

func queryWorkloads(t *testing.T, h *harness.Harness) (downstream, upstream, gateway workload) {
	t.Helper()
	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	h.ClickHouse.QueryRow(t, `
		SELECT toString(downstream_kind), downstream_namespace, downstream_pod, downstream_node,
		       downstream_owner_kind, downstream_owner_name, downstream_pod_labels, downstream_namespace_labels,
		       toString(upstream_kind), upstream_namespace, upstream_pod, upstream_node,
		       upstream_owner_kind, upstream_owner_name, upstream_pod_labels, upstream_namespace_labels,
		       toString(gateway_kind), gateway_namespace, gateway_pod, gateway_node,
		       gateway_owner_kind, gateway_owner_name, gateway_pod_labels, gateway_namespace_labels
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&downstream.kind, &downstream.namespace, &downstream.pod, &downstream.node,
		&downstream.ownerKind, &downstream.ownerName, &downstream.podLabels, &downstream.namespaceLabels,
		&upstream.kind, &upstream.namespace, &upstream.pod, &upstream.node,
		&upstream.ownerKind, &upstream.ownerName, &upstream.podLabels, &upstream.namespaceLabels,
		&gateway.kind, &gateway.namespace, &gateway.pod, &gateway.node,
		&gateway.ownerKind, &gateway.ownerName, &gateway.podLabels, &gateway.namespaceLabels)
	return downstream, upstream, gateway
}

// Harness streams connect from 127.0.0.1, which is the Gateway Workload's
// address here.
func TestWorkloadColumnsLandInClickHouse(t *testing.T) {
	t.Parallel()
	h := harness.New(t,
		harness.WithConfig(func(cfg *config.Config, _ string) {
			cfg.Kubernetes.PodLabels = []string{"app.kubernetes.io/name"}
			cfg.Kubernetes.NamespaceLabels = []string{"tier"}
		}),
		harness.WithKubeObjects(
			labelled(namespace("shop"), map[string]string{"tier": "prod", "kubernetes.io/metadata.name": "shop"}),
			labelled(namespace("envoy-gateway-system"), map[string]string{"tier": "edge"}),
			owned(replicaSet("envoy-gateway-system", "envoy-default-6f7d9c"), controller("apps/v1", "Deployment", "envoy-default")),
			owned(labelled(pod("shop", "frontend-0", "worker-1", "10.244.1.5"),
				map[string]string{"app.kubernetes.io/name": "frontend", "pod-template-hash": "7d9c"}),
				controller("apps/v1", "StatefulSet", "frontend")),
			owned(pod("payments", "api-0", "worker-2", "10.244.2.9", "fd00:244::9"), controller("apps/v1", "StatefulSet", "api")),
			owned(labelled(pod("envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1", "127.0.0.1"),
				map[string]string{"app.kubernetes.io/name": "envoy"}),
				controller("apps/v1", "ReplicaSet", "envoy-default-6f7d9c")),
		),
	)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "envoy-default-6f7d9c-abcde"})

	stream.SendHTTP(t, entry("10.244.1.5", "fd00:244::9"))

	downstream, upstream, gateway := queryWorkloads(t, h)
	empty := map[string]string{}
	assertDeepEqual(t, "downstream", downstream, workload{"pod", "shop", "frontend-0", "worker-1", "StatefulSet", "frontend",
		map[string]string{"app.kubernetes.io/name": "frontend"}, map[string]string{"tier": "prod"}})
	assertDeepEqual(t, "upstream", upstream, workload{"pod", "payments", "api-0", "worker-2", "StatefulSet", "api", empty, empty})
	assertDeepEqual(t, "gateway", gateway, workload{"pod", "envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1",
		"Deployment", "envoy-default", map[string]string{"app.kubernetes.io/name": "envoy"}, map[string]string{"tier": "edge"}})
}

func TestKubernetesMetricsReflectCacheAndResolutions(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithKubeObjects(
		namespace("shop"), namespace("payments"), namespace("kube-system"),
		node("worker-1", "192.168.10.1"),
		pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.5"),
		pod("payments", "api-5f6b-xyz12", "worker-1", "10.244.2.9"),
	))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})

	stream.SendHTTP(t,
		entry("10.244.1.5", "10.244.2.9"),
		entry("192.168.10.1", "10.244.2.9"),
		entry("203.0.113.7", ""),
	)
	h.AwaitCount(t, 3, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)

	_, body := h.AdminGet(t, "/metrics")
	for _, line := range []string{
		`auspex_kubernetes_informer_synced{resource="pods"} 1`,
		`auspex_kubernetes_informer_synced{resource="nodes"} 1`,
		`auspex_kubernetes_informer_synced{resource="namespaces"} 1`,
		`auspex_kubernetes_cache_objects{resource="pods"} 2`,
		`auspex_kubernetes_cache_objects{resource="nodes"} 1`,
		`auspex_kubernetes_cache_objects{resource="namespaces"} 3`,
		`auspex_kubernetes_informer_synced{resource="replicasets"} 1`,
		`auspex_kubernetes_informer_synced{resource="jobs"} 1`,
		`auspex_kubernetes_cache_objects{resource="replicasets"} 0`,
		`auspex_kubernetes_cache_objects{resource="jobs"} 0`,
		`auspex_kubernetes_resolutions_total{kind="pod",role="downstream"} 1`,
		`auspex_kubernetes_resolutions_total{kind="node",role="downstream"} 1`,
		`auspex_kubernetes_resolutions_total{kind="external",role="downstream"} 1`,
		`auspex_kubernetes_resolutions_total{kind="pod",role="upstream"} 2`,
		`auspex_kubernetes_resolutions_total{kind="none",role="upstream"} 1`,
		`auspex_kubernetes_resolutions_total{kind="external",role="gateway"} 3`,
	} {
		if !strings.Contains(body, line+"\n") {
			t.Errorf("/metrics lacks %q", line)
		}
	}
}

// The Peer Address comes from the direct downstream connection, so neither
// X-Forwarded-For nor the Client Address derived from it reach Kubernetes
// Enrichment.
func TestSpoofedForwardedForDoesNotImpersonatePod(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithKubeObjects(pod("payments", "api-5f6b-xyz12", "worker-2", "10.244.2.9")))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})
	spoofed := entry("203.0.113.7", "")
	spoofed.CommonProperties.DownstreamRemoteAddress = harness.SocketAddress("10.244.2.9", 40000)
	spoofed.Request = &datav3.HTTPRequestProperties{ForwardedFor: "10.244.2.9"}

	stream.SendHTTP(t, spoofed)

	downstream, _, _ := queryWorkloads(t, h)
	assertEqual(t, "downstream_kind", downstream.kind, "external")
	assertEqual(t, "downstream_pod", downstream.pod, "")
}
