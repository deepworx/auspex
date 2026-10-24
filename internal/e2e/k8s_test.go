package e2e

import (
	"strings"
	"testing"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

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

type workload struct{ kind, namespace, pod, node string }

func queryWorkloads(t *testing.T, h *harness.Harness) (downstream, upstream, gateway workload) {
	t.Helper()
	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	h.ClickHouse.QueryRow(t, `
		SELECT toString(downstream_kind), downstream_namespace, downstream_pod, downstream_node,
		       toString(upstream_kind), upstream_namespace, upstream_pod, upstream_node,
		       toString(gateway_kind), gateway_namespace, gateway_pod, gateway_node
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&downstream.kind, &downstream.namespace, &downstream.pod, &downstream.node,
		&upstream.kind, &upstream.namespace, &upstream.pod, &upstream.node,
		&gateway.kind, &gateway.namespace, &gateway.pod, &gateway.node)
	return downstream, upstream, gateway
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

func TestDownstreamAndUpstreamResolveToPods(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithKubeObjects(
		namespace("shop"), namespace("payments"),
		node("worker-1", "192.168.10.1"), node("worker-2", "192.168.10.2"),
		pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.5"),
		pod("payments", "api-5f6b-xyz12", "worker-2", "10.244.2.9", "fd00:244::9"),
	))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})

	stream.SendHTTP(t, entry("10.244.1.5", "fd00:244::9"))

	downstream, upstream, _ := queryWorkloads(t, h)
	assertEqual(t, "downstream", downstream, workload{"pod", "shop", "frontend-7d9c-abcde", "worker-1"})
	assertEqual(t, "upstream", upstream, workload{"pod", "payments", "api-5f6b-xyz12", "worker-2"})
}

func TestHostNetworkCallerAndKubeletResolveToNode(t *testing.T) {
	t.Parallel()
	hostNetworkPod := pod("monitoring", "node-exporter-abcde", "worker-1", "192.168.10.1")
	hostNetworkPod.Spec.HostNetwork = true
	h := harness.New(t, harness.WithKubeObjects(
		node("worker-1", "192.168.10.1", "2001:db8:10::1"),
		node("worker-2", "192.168.10.2", "198.51.100.2"),
		hostNetworkPod,
	))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})

	stream.SendHTTP(t, entry("192.168.10.1", "198.51.100.2"))

	downstream, upstream, _ := queryWorkloads(t, h)
	assertEqual(t, "downstream", downstream, workload{kind: "node", node: "worker-1"})
	assertEqual(t, "upstream", upstream, workload{kind: "node", node: "worker-2"})
}

func TestAddressesInsidePodCIDRWithoutPodAreUnresolved(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.Kubernetes.PodCIDRs = []string{"10.244.0.0/16", "fd00:244::/56"}
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})

	stream.SendHTTP(t, entry("10.244.3.3", "fd00:244::77"))

	downstream, upstream, _ := queryWorkloads(t, h)
	assertEqual(t, "downstream", downstream, workload{kind: "unresolved"})
	assertEqual(t, "upstream", upstream, workload{kind: "unresolved"})
}

func TestAddressesOutsideClusterAreExternal(t *testing.T) {
	t.Parallel()
	h := harness.New(t,
		harness.WithConfig(func(cfg *config.Config, _ string) { cfg.Kubernetes.PodCIDRs = []string{"10.244.0.0/16"} }),
		harness.WithKubeObjects(node("worker-1", "192.168.10.1")),
	)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})

	stream.SendHTTP(t, entry("203.0.113.7", "2001:db8::1"))

	downstream, upstream, _ := queryWorkloads(t, h)
	assertEqual(t, "downstream", downstream, workload{kind: "external"})
	assertEqual(t, "upstream", upstream, workload{kind: "external"})
}

func TestMissingAddressesAreNone(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})

	stream.SendHTTP(t, entry("", ""))

	downstream, upstream, _ := queryWorkloads(t, h)
	assertEqual(t, "downstream", downstream, workload{kind: "none"})
	assertEqual(t, "upstream", upstream, workload{kind: "none"})
}

// Harness streams connect from 127.0.0.1, which is the Gateway Workload's
// address in these tests.
func TestGatewayResolvesFromStreamPeer(t *testing.T) {
	t.Parallel()
	inPodCIDR := harness.WithConfig(func(cfg *config.Config, _ string) { cfg.Kubernetes.PodCIDRs = []string{"127.0.0.0/8"} })
	cases := []struct {
		name   string
		nodeID string
		opts   []harness.Option
		want   workload
	}{
		{
			name:   "pod",
			nodeID: "envoy-gw-abcde",
			opts:   []harness.Option{harness.WithKubeObjects(pod("envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1", "127.0.0.1"))},
			want:   workload{"pod", "envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1"},
		},
		{
			name:   "node",
			nodeID: "envoy-gw-abcde",
			opts:   []harness.Option{harness.WithKubeObjects(node("edge-1", "127.0.0.1"))},
			want:   workload{kind: "node", node: "edge-1"},
		},
		{
			name:   "unresolved peer falls back to node.id",
			nodeID: "standalone-envoy-1",
			opts:   []harness.Option{inPodCIDR},
			want:   workload{kind: "unresolved", pod: "standalone-envoy-1"},
		},
		{
			name:   "external peer falls back to node.id",
			nodeID: "standalone-envoy-1",
			want:   workload{kind: "external", pod: "standalone-envoy-1"},
		},
		{
			name: "unresolved without node.id",
			opts: []harness.Option{inPodCIDR},
			want: workload{kind: "unresolved"},
		},
		{
			name: "external without node.id",
			want: workload{kind: "external"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := harness.New(t, tc.opts...)
			stream := h.OpenStream(t, harness.Identifier{NodeID: tc.nodeID})

			stream.SendHTTP(t, entry("", ""))

			_, _, gateway := queryWorkloads(t, h)
			assertEqual(t, "gateway", gateway, tc.want)
		})
	}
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

func TestSpoofedForwardedForDoesNotImpersonatePod(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithKubeObjects(pod("payments", "api-5f6b-xyz12", "worker-2", "10.244.2.9")))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})
	spoofed := entry("203.0.113.7", "")
	spoofed.CommonProperties.DownstreamRemoteAddress = harness.SocketAddress("10.244.2.9", 40000)
	spoofed.Request = &datav3.HTTPRequestProperties{ForwardedFor: "10.244.2.9"}

	stream.SendHTTP(t, spoofed)

	downstream, _, _ := queryWorkloads(t, h)
	assertEqual(t, "downstream", downstream, workload{kind: "external"})
}
