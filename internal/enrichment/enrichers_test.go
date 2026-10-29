package enrichment_test

import (
	"log/slog"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/geoip"
	"github.com/deepworx/auspex/internal/k8s"
	"github.com/deepworx/auspex/internal/row"
)

// testMMDB is one of the MaxMind test MMDBs the e2e tests also use.
func testMMDB(name string) string {
	return filepath.Join("..", "e2e", "testdata", "geoip", name)
}

func newGeoIP() *geoip.Enricher {
	return geoip.New(config.GeoIP{
		CityDatabase: testMMDB("GeoIP2-City-Test.mmdb"),
		ASNDatabase:  testMMDB("GeoLite2-ASN-Test.mmdb"),
	}, clock.RealClock{}, prometheus.NewRegistry(), slog.New(slog.DiscardHandler))
}

func fromClient(ip string) *alsv3.StreamAccessLogsMessage {
	c := common()
	c.DownstreamRemoteAddress = socketAddress(ip, 40000)
	return httpLogs(gateway, httpEntry(c))
}

func TestClientAddressGetsGeoAndASN(t *testing.T) {
	t.Parallel()
	e := newEnrichment(nil, newGeoIP())
	linkoping := func(r *row.Row) {
		r.ClientCountry = "SE"
		r.ClientSubdivision = "Östergötland County"
		r.ClientCity = "Linköping"
		r.ClientLatitude, r.ClientLongitude = 58.4167, 15.6167
		r.ClientAccuracyRadius = 76
		r.ClientASN, r.ClientASOrg = 29518, "Bredband2 AB"
	}
	cases := []struct {
		ip  string
		geo func(*row.Row)
	}{
		{"89.160.20.130", linkoping},
		{"::ffff:89.160.20.130", linkoping},
		{"9.9.9.9", nil},         // public, absent from the test MMDBs
		{"10.1.2.3", nil},        // RFC 1918
		{"100.64.0.1", nil},      // CGNAT
		{"127.0.0.1", nil},       // loopback
		{"169.254.1.1", nil},     // link-local
		{"fd00::1", nil},         // ULA
		{"::ffff:10.0.0.1", nil}, // IPv4-mapped RFC 1918
		{"fe80::1", nil},         // link-local
	}
	for _, tc := range cases {
		t.Run(tc.ip, func(t *testing.T) {
			t.Parallel()
			wantRow := want(func(r *row.Row) { r.ClientAddress, r.ClientPort = mapped(tc.ip), 40000 })
			if tc.geo != nil {
				tc.geo(&wantRow)
			}
			assertRows(t, enrichAll(e.Enrichment, netip.Addr{}, fromClient(tc.ip)), []row.Row{wantRow})
		})
	}
}

func pod(namespace, name, node, ip string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(namespace + "/" + name)},
		Spec:       corev1.PodSpec{NodeName: node},
		Status:     corev1.PodStatus{PodIP: ip, PodIPs: []corev1.PodIP{{IP: ip}}},
	}
}

func node(name, address string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: address}}},
	}
}

// newKubernetes returns a synced Kubernetes enricher watching objects.
func newKubernetes(t *testing.T, cfg config.Kubernetes, objects ...runtime.Object) *k8s.Enricher {
	t.Helper()
	e := k8s.New(fake.NewClientset(objects...), cfg, clock.RealClock{}, prometheus.NewRegistry())
	e.Start(t.Context())
	t.Cleanup(e.Shutdown)
	deadline := time.Now().Add(10 * time.Second)
	for !e.Synced() {
		if time.Now().After(deadline) {
			t.Fatal("informers did not sync")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return e
}

func TestGatewayWorkloadResolvesFromStreamPeerAndNodeID(t *testing.T) {
	t.Parallel()
	cfg := config.Default().Kubernetes
	cfg.PodCIDRs = []string{"10.244.0.0/16"}
	kubernetes := newKubernetes(t, cfg,
		pod("envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1", "10.244.0.7"),
		node("edge-1", "192.168.10.1"),
	)
	e := newEnrichment(nil, kubernetes)
	cases := []struct {
		name   string
		peer   string
		nodeID string
		want   func(*row.Row)
	}{
		{
			name: "pod", peer: "10.244.0.7", nodeID: "envoy-gw-abcde",
			want: func(r *row.Row) {
				r.GatewayKind, r.GatewayNamespace, r.GatewayPod, r.GatewayNode = row.KindPod, "envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1"
			},
		},
		{
			name: "node", peer: "192.168.10.1", nodeID: "envoy-gw-abcde",
			want: func(r *row.Row) { r.GatewayKind, r.GatewayNode = row.KindNode, "edge-1" },
		},
		{
			name: "unresolved peer falls back to node.id", peer: "10.244.9.9", nodeID: "standalone-envoy-1",
			want: func(r *row.Row) { r.GatewayKind, r.GatewayPod = row.KindUnresolved, "standalone-envoy-1" },
		},
		{
			name: "external peer falls back to node.id", peer: "203.0.113.7", nodeID: "standalone-envoy-1",
			want: func(r *row.Row) { r.GatewayKind, r.GatewayPod = row.KindExternal, "standalone-envoy-1" },
		},
		{
			name: "unknown peer falls back to node.id", nodeID: "standalone-envoy-1",
			want: func(r *row.Row) { r.GatewayPod = "standalone-envoy-1" },
		},
		{
			name: "external without node.id", peer: "203.0.113.7",
			want: func(r *row.Row) { r.GatewayKind = row.KindExternal },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var peer netip.Addr
			if tc.peer != "" {
				peer = netip.MustParseAddr(tc.peer)
			}

			got := enrichAll(e.Enrichment, peer, httpLogs(identifier(tc.nodeID, "", ""), httpEntry(common())))

			assertRows(t, got, []row.Row{want(tc.want, func(r *row.Row) {
				r.SourceNodeID, r.SourceNodeCluster, r.SourceLogName = tc.nodeID, "", ""
			})})
		})
	}
}

// The Downstream Workload follows the Peer Address, never the
// header-derived Client Address, so a spoofed X-Forwarded-For can't
// impersonate a pod.
func TestDownstreamAndUpstreamWorkloadsResolveFromPeerAndUpstreamAddress(t *testing.T) {
	t.Parallel()
	kubernetes := newKubernetes(t, config.Default().Kubernetes,
		pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.5"),
		pod("payments", "api-5f6b-xyz12", "worker-2", "10.244.2.9"),
	)
	e := newEnrichment(nil, kubernetes)
	c := common()
	c.DownstreamRemoteAddress = socketAddress("10.244.2.9", 40000)
	c.DownstreamDirectRemoteAddress = socketAddress("10.244.1.5", 40000)
	c.UpstreamRemoteAddress = socketAddress("10.244.2.9", 8080)
	spoofed := httpEntry(c)
	spoofed.Request = &datav3.HTTPRequestProperties{ForwardedFor: "10.244.2.9"}

	got := enrichAll(e.Enrichment, netip.Addr{}, httpLogs(gateway, spoofed))

	assertRows(t, got, []row.Row{want(func(r *row.Row) {
		r.ClientAddress, r.ClientPort = mapped("10.244.2.9"), 40000
		r.PeerAddress, r.PeerPort = mapped("10.244.1.5"), 40000
		r.UpstreamAddress, r.UpstreamPort = mapped("10.244.2.9"), 8080
		r.ForwardedFor = "10.244.2.9"
		r.DownstreamKind, r.DownstreamNamespace, r.DownstreamPod, r.DownstreamNode = row.KindPod, "shop", "frontend-7d9c-abcde", "worker-1"
		r.UpstreamKind, r.UpstreamNamespace, r.UpstreamPod, r.UpstreamNode = row.KindPod, "payments", "api-5f6b-xyz12", "worker-2"
		r.GatewayPod = "gw-pod"
	})})
}
