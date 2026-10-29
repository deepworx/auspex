package k8s

import (
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/row"
)

func labelledPod(namespace, name, node, ip, owner string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name, UID: types.UID(namespace + "/" + name),
			Labels:          map[string]string{"team": namespace},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: owner, Controller: new(true)}},
		},
		Spec:   corev1.PodSpec{NodeName: node},
		Status: corev1.PodStatus{PodIPs: []corev1.PodIP{{IP: ip}}},
	}
}

type roleColumns struct {
	kind, namespace, pod, node, ownerKind, ownerName string
	podLabels, namespaceLabels                       map[string]string
}

// Each role's columns come from its own address; the Downstream Workload
// from the Peer Address, not the Client Address that X-Forwarded-For sets.
func TestEnrichWritesEveryRolesColumns(t *testing.T) {
	t.Parallel()
	cfg := config.Default().Kubernetes
	cfg.PodLabels = []string{"team"}
	cfg.NamespaceLabels = []string{"tier"}
	d := NewDirectory(cfg, clocktesting.NewFakeClock(epoch))
	for _, obj := range []any{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop", Labels: map[string]string{"tier": "prod"}}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "payments", Labels: map[string]string{"tier": "pci"}}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "edge", Labels: map[string]string{"tier": "edge"}}},
		labelledPod("shop", "frontend-0", "worker-1", "10.244.1.1", "frontend"),
		labelledPod("payments", "api-0", "worker-2", "10.244.1.2", "api"),
		labelledPod("edge", "envoy-0", "worker-3", "10.244.1.3", "envoy"),
		labelledPod("ops", "impersonated-0", "worker-3", "10.244.1.4", "impersonated"),
	} {
		d.Upsert(obj)
	}
	e := newEnricher(d, prometheus.NewRegistry())
	r := row.New()
	r.Timestamp = epoch
	r.PeerAddress = netip.MustParseAddr("::ffff:10.244.1.1")
	r.ClientAddress = netip.MustParseAddr("::ffff:10.244.1.4")
	r.UpstreamAddress = netip.MustParseAddr("::ffff:10.244.1.2")

	e.ForStream(enrich.Stream{Peer: netip.MustParseAddr("10.244.1.3"), NodeID: "envoy-0"}).Enrich(&r)

	for role, tc := range map[string]struct{ got, want roleColumns }{
		RoleDownstream: {
			roleColumns{r.DownstreamKind, r.DownstreamNamespace, r.DownstreamPod, r.DownstreamNode,
				r.DownstreamOwnerKind, r.DownstreamOwnerName, r.DownstreamPodLabels, r.DownstreamNamespaceLabels},
			roleColumns{"pod", "shop", "frontend-0", "worker-1", "StatefulSet", "frontend", map[string]string{"team": "shop"}, map[string]string{"tier": "prod"}},
		},
		RoleUpstream: {
			roleColumns{r.UpstreamKind, r.UpstreamNamespace, r.UpstreamPod, r.UpstreamNode,
				r.UpstreamOwnerKind, r.UpstreamOwnerName, r.UpstreamPodLabels, r.UpstreamNamespaceLabels},
			roleColumns{"pod", "payments", "api-0", "worker-2", "StatefulSet", "api", map[string]string{"team": "payments"}, map[string]string{"tier": "pci"}},
		},
		RoleGateway: {
			roleColumns{r.GatewayKind, r.GatewayNamespace, r.GatewayPod, r.GatewayNode,
				r.GatewayOwnerKind, r.GatewayOwnerName, r.GatewayPodLabels, r.GatewayNamespaceLabels},
			roleColumns{"pod", "edge", "envoy-0", "worker-3", "StatefulSet", "envoy", map[string]string{"team": "edge"}, map[string]string{"tier": "edge"}},
		},
	} {
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s columns = %+v, want %+v", role, tc.got, tc.want)
		}
	}
}

func TestEnrichCountsResolutionsByRoleAndKind(t *testing.T) {
	t.Parallel()
	cfg := config.Default().Kubernetes
	d := NewDirectory(cfg, clocktesting.NewFakeClock(epoch))
	d.Upsert(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1"},
		Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.168.10.1"}}},
	})
	d.Upsert(labelledPod("shop", "frontend-0", "worker-1", "10.244.1.5", "frontend"))
	d.Upsert(labelledPod("payments", "api-0", "worker-1", "10.244.2.9", "api"))
	reg := prometheus.NewRegistry()
	e := newEnricher(d, reg)
	stream := e.ForStream(enrich.Stream{NodeID: "gw-1"})

	for _, addrs := range [][2]string{{"10.244.1.5", "10.244.2.9"}, {"192.168.10.1", "10.244.2.9"}, {"203.0.113.7", ""}} {
		r := row.New()
		r.Timestamp = epoch
		r.PeerAddress = netip.MustParseAddr(addrs[0])
		if addrs[1] != "" {
			r.UpstreamAddress = netip.MustParseAddr(addrs[1])
		}
		stream.Enrich(&r)
	}

	got := resolutions(t, reg)
	want := map[[2]string]float64{
		{"downstream", "pod"}:      1,
		{"downstream", "node"}:     1,
		{"downstream", "external"}: 1,
		{"upstream", "pod"}:        2,
		{"upstream", "none"}:       1,
		{"gateway", "none"}:        3,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("auspex_kubernetes_resolutions_total = %v, want %v", got, want)
	}
}

func resolutions(t *testing.T, reg *prometheus.Registry) map[[2]string]float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	counts := map[[2]string]float64{}
	for _, family := range families {
		if family.GetName() != "auspex_kubernetes_resolutions_total" {
			continue
		}
		for _, m := range family.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			counts[[2]string{labels["role"], labels["kind"]}] = m.GetCounter().GetValue()
		}
	}
	return counts
}

// The pruner runs on the Directory's clock: once the retention has passed,
// the next tick releases the tombstone and pod_tombstones drops to 0.
func TestPrunerReleasesTombstonesAfterRetention(t *testing.T) {
	t.Parallel()
	clk := clocktesting.NewFakeClock(epoch)
	cfg := config.Default().Kubernetes
	cfg.TombstoneRetention = 5 * time.Minute
	d := NewDirectory(cfg, clk)
	reg := prometheus.NewRegistry()
	newEnricher(d, reg)
	frontend := labelledPod("shop", "frontend-0", "worker-1", "10.244.1.5", "frontend")
	d.Upsert(frontend)
	d.Delete(frontend)
	if got := podTombstones(t, reg); got != 1 {
		t.Fatalf("pod_tombstones after deletion = %v, want 1", got)
	}

	go d.pruneTombstones(t.Context())
	await(t, "pruner ticker", clk.HasWaiters)
	clk.Step(5 * time.Minute)

	await(t, "pod_tombstones = 0", func() bool { return podTombstones(t, reg) == 0 })
}

// await gives the pruner goroutine time to react to the fake clock.
func await(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func podTombstones(t *testing.T, reg *prometheus.Registry) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "auspex_kubernetes_cache_objects" {
			continue
		}
		for _, m := range family.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "resource" && l.GetValue() == "pod_tombstones" {
					return m.GetGauge().GetValue()
				}
			}
		}
	}
	t.Fatal("pod_tombstones gauge not registered")
	return 0
}
