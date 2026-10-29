package k8s_test

import (
	"net/netip"
	"reflect"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/k8s"
)

var epoch = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

func pod(namespace, name, node string, ips ...string) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(namespace + "/" + name)},
		Spec:       corev1.PodSpec{NodeName: node},
	}
	for _, ip := range ips {
		p.Status.PodIPs = append(p.Status.PodIPs, corev1.PodIP{IP: ip})
	}
	return p
}

func node(name string, addresses ...string) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
	n.Status.Addresses = append(n.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeHostName, Address: name})
	for _, a := range addresses {
		n.Status.Addresses = append(n.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: a})
	}
	return n
}

func namespace(name string, labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

func controller(apiVersion, kind, name string) []metav1.OwnerReference {
	return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: name, Controller: new(true)}}
}

func owned(p *corev1.Pod, owners []metav1.OwnerReference) *corev1.Pod {
	p.OwnerReferences = owners
	return p
}

func labelled(p *corev1.Pod, labels map[string]string) *corev1.Pod {
	p.Labels = labels
	return p
}

func createdAt(p *corev1.Pod, created time.Time) *corev1.Pod {
	p.CreationTimestamp = metav1.NewTime(created)
	return p
}

func replicaSet(namespace, name string, owners []metav1.OwnerReference) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, OwnerReferences: owners}}
}

func job(namespace, name string, owners []metav1.OwnerReference) *batchv1.Job {
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, OwnerReferences: owners}}
}

func newDirectory(t *testing.T, configure func(*config.Kubernetes), objs ...any) (*k8s.Directory, *clocktesting.FakeClock) {
	t.Helper()
	cfg := config.Default().Kubernetes
	if configure != nil {
		configure(&cfg)
	}
	clk := clocktesting.NewFakeClock(epoch)
	d := k8s.NewDirectory(cfg, clk)
	for _, obj := range objs {
		d.Upsert(obj)
	}
	return d, clk
}

func withPodCIDRs(cidrs ...string) func(*config.Kubernetes) {
	return func(cfg *config.Kubernetes) { cfg.PodCIDRs = cidrs }
}

func assertWorkload(t *testing.T, what string, got, want k8s.Workload) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

func TestResolutionPolicy(t *testing.T) {
	t.Parallel()
	hostNetworkPod := pod("monitoring", "node-exporter-abcde", "worker-1", "192.168.10.1")
	hostNetworkPod.Spec.HostNetwork = true
	d, _ := newDirectory(t, withPodCIDRs("10.244.0.0/16", "fd00:244::/56"),
		node("worker-1", "192.168.10.1", "2001:db8:10::1"),
		node("worker-2", "192.168.10.2"),
		hostNetworkPod,
		pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.5"),
		pod("payments", "api-5f6b-xyz12", "worker-2", "10.244.2.9", "fd00:244::9"),
	)
	frontend := k8s.Workload{Kind: "pod", Namespace: "shop", Pod: "frontend-7d9c-abcde", Node: "worker-1"}
	api := k8s.Workload{Kind: "pod", Namespace: "payments", Pod: "api-5f6b-xyz12", Node: "worker-2"}
	cases := []struct {
		addr netip.Addr
		want k8s.Workload
	}{
		{netip.Addr{}, k8s.Workload{Kind: "none"}},
		{netip.IPv4Unspecified(), k8s.Workload{Kind: "none"}},
		{netip.IPv6Unspecified(), k8s.Workload{Kind: "none"}},
		{netip.MustParseAddr("192.168.10.1"), k8s.Workload{Kind: "node", Node: "worker-1"}},
		{netip.MustParseAddr("2001:db8:10::1"), k8s.Workload{Kind: "node", Node: "worker-1"}},
		{netip.MustParseAddr("192.168.10.2"), k8s.Workload{Kind: "node", Node: "worker-2"}},
		{netip.MustParseAddr("10.244.1.5"), frontend},
		{netip.MustParseAddr("::ffff:10.244.1.5"), frontend},
		{netip.MustParseAddr("10.244.2.9"), api},
		{netip.MustParseAddr("fd00:244::9"), api},
		{netip.MustParseAddr("10.244.3.3"), k8s.Workload{Kind: "unresolved"}},
		{netip.MustParseAddr("fd00:244::77"), k8s.Workload{Kind: "unresolved"}},
		{netip.MustParseAddr("203.0.113.7"), k8s.Workload{Kind: "external"}},
		{netip.MustParseAddr("2001:db8::1"), k8s.Workload{Kind: "external"}},
	}
	for _, tc := range cases {
		assertWorkload(t, "Resolve("+tc.addr.String()+")", d.Resolve(tc.addr, epoch), tc.want)
	}
}

func TestDeletedObjectsStopResolving(t *testing.T) {
	t.Parallel()
	frontend := pod("shop", "frontend-0", "worker-1", "10.244.1.5")
	worker := node("worker-1", "192.168.10.1")
	d, clk := newDirectory(t, withPodCIDRs("10.244.0.0/16"), frontend, worker)

	d.Delete(frontend)
	d.Delete(worker)
	clk.Step(time.Second)

	assertWorkload(t, "deleted pod", d.Resolve(netip.MustParseAddr("10.244.1.5"), clk.Now()), k8s.Workload{Kind: "unresolved"})
	assertWorkload(t, "deleted node", d.Resolve(netip.MustParseAddr("192.168.10.1"), clk.Now()), k8s.Workload{Kind: "external"})
}

// Pod B is created before pod A's deletion is seen, as in a rolling update:
// its creation predates the IP handover, yet entries that started while A
// still held the IP stay attributed to A.
func TestReusedPodIPResolvesByEntryStartTime(t *testing.T) {
	t.Parallel()
	podA := owned(createdAt(pod("shop", "frontend-0", "worker-1", "10.244.1.5", "fd00:244::5"), epoch.Add(-time.Hour)),
		controller("apps/v1", "StatefulSet", "frontend"))
	d, clk := newDirectory(t, nil, podA)

	d.Upsert(owned(createdAt(pod("payments", "api-0", "worker-2", "10.244.1.5", "fd00:244::5"), clk.Now()),
		controller("apps/v1", "StatefulSet", "api")))
	d.Delete(podA)
	clk.Step(time.Second)
	before, after := epoch.Add(-30*time.Minute), clk.Now()

	a := k8s.Workload{Kind: "pod", Namespace: "shop", Pod: "frontend-0", Node: "worker-1", OwnerKind: "StatefulSet", OwnerName: "frontend"}
	b := k8s.Workload{Kind: "pod", Namespace: "payments", Pod: "api-0", Node: "worker-2", OwnerKind: "StatefulSet", OwnerName: "api"}
	for _, ip := range []string{"10.244.1.5", "fd00:244::5"} {
		addr := netip.MustParseAddr(ip)
		assertWorkload(t, ip+" before handover", d.Resolve(addr, before), a)
		assertWorkload(t, ip+" after handover", d.Resolve(addr, after), b)
	}
}

func TestDeletedPodStopsResolvingAfterTombstoneRetention(t *testing.T) {
	t.Parallel()
	frontend := createdAt(pod("shop", "frontend-0", "worker-1", "10.244.1.5"), epoch.Add(-time.Hour))
	d, clk := newDirectory(t, func(cfg *config.Kubernetes) {
		cfg.PodCIDRs = []string{"10.244.0.0/16"}
		cfg.TombstoneRetention = 5 * time.Minute
	}, frontend)
	addr, longConnection := netip.MustParseAddr("10.244.1.5"), epoch.Add(-30*time.Minute)

	d.Delete(frontend)
	assertWorkload(t, "within retention", d.Resolve(addr, longConnection),
		k8s.Workload{Kind: "pod", Namespace: "shop", Pod: "frontend-0", Node: "worker-1"})
	clk.Step(5 * time.Minute)
	assertWorkload(t, "after retention", d.Resolve(addr, longConnection), k8s.Workload{Kind: "unresolved"})
}

// An entry without a start time resolves as of now: a live pod matches
// although it was created after the zero time, a pod deleted before does not.
func TestUnknownStartTimeMeansNow(t *testing.T) {
	t.Parallel()
	deleted := createdAt(pod("shop", "frontend-0", "worker-1", "10.244.1.6"), epoch.Add(-time.Hour))
	d, clk := newDirectory(t, nil, createdAt(pod("shop", "frontend-1", "worker-1", "10.244.1.5"), epoch.Add(-time.Hour)), deleted)
	d.Delete(deleted)
	clk.Step(time.Second)

	for _, start := range []time.Time{{}, time.Unix(0, 0)} {
		assertWorkload(t, "live pod at "+start.String(), d.Resolve(netip.MustParseAddr("10.244.1.5"), start),
			k8s.Workload{Kind: "pod", Namespace: "shop", Pod: "frontend-1", Node: "worker-1"})
		assertWorkload(t, "deleted pod at "+start.String(), d.Resolve(netip.MustParseAddr("10.244.1.6"), start),
			k8s.Workload{Kind: "external"})
	}
}

func TestWorkloadOwnerIsTopMostWatchedController(t *testing.T) {
	t.Parallel()
	notController := []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "not-a-controller"}}
	d, _ := newDirectory(t, nil,
		replicaSet("shop", "frontend-7d9c", controller("apps/v1", "Deployment", "frontend")),
		owned(pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.1"), controller("apps/v1", "ReplicaSet", "frontend-7d9c")),
		job("ops", "backup-29000000", controller("batch/v1", "CronJob", "backup")),
		owned(pod("ops", "backup-29000000-xk2p9", "worker-1", "10.244.1.2"), controller("batch/v1", "Job", "backup-29000000")),
		job("ops", "migrate", nil),
		owned(pod("ops", "migrate-q8z7v", "worker-1", "10.244.1.3"), controller("batch/v1", "Job", "migrate")),
		owned(pod("data", "postgres-0", "worker-1", "10.244.1.4"), controller("apps/v1", "StatefulSet", "postgres")),
		owned(pod("data", "pg-cluster-1", "worker-1", "10.244.1.5"), controller("postgresql.cnpg.io/v1", "Cluster", "pg-cluster")),
		owned(pod("kube-system", "kube-apiserver-worker-1", "worker-1", "10.244.1.6"), controller("v1", "Node", "worker-1")),
		owned(pod("shop", "orphan-rs-pod", "worker-1", "10.244.1.7"), controller("apps/v1", "ReplicaSet", "gone-5f6b")),
		owned(pod("shop", "debug", "worker-1", "10.244.1.8"), notController),
		owned(pod("other", "same-name-rs-pod", "worker-1", "10.244.1.9"), controller("apps/v1", "ReplicaSet", "frontend-7d9c")),
	)
	cases := []struct{ ip, ownerKind, ownerName string }{
		{"10.244.1.1", "Deployment", "frontend"},
		{"10.244.1.2", "CronJob", "backup"},
		{"10.244.1.3", "Job", "migrate"},
		{"10.244.1.4", "StatefulSet", "postgres"},
		{"10.244.1.5", "Cluster", "pg-cluster"},
		{"10.244.1.6", "Node", "worker-1"},
		{"10.244.1.7", "ReplicaSet", "gone-5f6b"},
		{"10.244.1.8", "", ""},
		{"10.244.1.9", "ReplicaSet", "frontend-7d9c"},
	}
	for _, tc := range cases {
		w := d.Resolve(netip.MustParseAddr(tc.ip), epoch)
		if w.OwnerKind != tc.ownerKind || w.OwnerName != tc.ownerName {
			t.Errorf("%s (%s) owner = %s/%s, want %s/%s", tc.ip, w.Pod, w.OwnerKind, w.OwnerName, tc.ownerKind, tc.ownerName)
		}
	}
}

// The Workload Owner is walked at lookup, so controllers that arrive after
// their pod, or are deleted, count from then on.
func TestWorkloadOwnerFollowsControllerEvents(t *testing.T) {
	t.Parallel()
	rs := replicaSet("shop", "frontend-7d9c", controller("apps/v1", "Deployment", "frontend"))
	d, _ := newDirectory(t, nil,
		owned(pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.1"), controller("apps/v1", "ReplicaSet", "frontend-7d9c")))
	owner := func() string {
		w := d.Resolve(netip.MustParseAddr("10.244.1.1"), epoch)
		return w.OwnerKind + "/" + w.OwnerName
	}

	if got := owner(); got != "ReplicaSet/frontend-7d9c" {
		t.Errorf("owner before ReplicaSet = %s", got)
	}
	d.Upsert(rs)
	if got := owner(); got != "Deployment/frontend" {
		t.Errorf("owner with ReplicaSet = %s", got)
	}
	d.Delete(rs)
	if got := owner(); got != "ReplicaSet/frontend-7d9c" {
		t.Errorf("owner after ReplicaSet deletion = %s", got)
	}
}

func TestOnlyAllowlistedLabelsAreRecorded(t *testing.T) {
	t.Parallel()
	objs := []any{
		namespace("shop", map[string]string{"tier": "prod", "kubernetes.io/metadata.name": "shop"}),
		namespace("payments", map[string]string{"kubernetes.io/metadata.name": "payments"}),
		labelled(pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.5"),
			map[string]string{"app.kubernetes.io/name": "frontend", "team": "shop", "pod-template-hash": "7d9c"}),
		labelled(pod("payments", "api-5f6b-xyz12", "worker-2", "10.244.2.9"),
			map[string]string{"pod-template-hash": "5f6b"}),
	}
	allowlisted, _ := newDirectory(t, func(cfg *config.Kubernetes) {
		cfg.PodLabels = []string{"app.kubernetes.io/name", "team"}
		cfg.NamespaceLabels = []string{"tier"}
	}, objs...)
	unlisted, _ := newDirectory(t, nil, objs...)
	cases := []struct {
		d               *k8s.Directory
		ip              string
		pod, namespaces map[string]string
	}{
		{allowlisted, "10.244.1.5", map[string]string{"app.kubernetes.io/name": "frontend", "team": "shop"}, map[string]string{"tier": "prod"}},
		{allowlisted, "10.244.2.9", nil, nil},
		{unlisted, "10.244.1.5", nil, nil},
	}
	for _, tc := range cases {
		w := tc.d.Resolve(netip.MustParseAddr(tc.ip), epoch)
		if !reflect.DeepEqual(w.PodLabels, tc.pod) || !reflect.DeepEqual(w.NamespaceLabels, tc.namespaces) {
			t.Errorf("%s labels = %v, %v; want %v, %v", tc.ip, w.PodLabels, w.NamespaceLabels, tc.pod, tc.namespaces)
		}
	}
}

func TestNamespaceLabelsFollowNamespaceEvents(t *testing.T) {
	t.Parallel()
	d, _ := newDirectory(t, func(cfg *config.Kubernetes) { cfg.NamespaceLabels = []string{"tier"} },
		namespace("shop", map[string]string{"tier": "prod"}),
		pod("shop", "frontend-0", "worker-1", "10.244.1.5"))
	labels := func() map[string]string { return d.Resolve(netip.MustParseAddr("10.244.1.5"), epoch).NamespaceLabels }

	d.Upsert(namespace("shop", map[string]string{"tier": "staging"}))
	if got := labels(); got["tier"] != "staging" {
		t.Errorf("after update = %v", got)
	}
	d.Delete(namespace("shop", nil))
	if got := labels(); got != nil {
		t.Errorf("after deletion = %v", got)
	}
}

func TestGatewayResolvesFromStreamPeer(t *testing.T) {
	t.Parallel()
	peer := netip.MustParseAddr("10.244.9.9")
	gatewayPod := owned(pod("envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1", "10.244.9.9"),
		controller("apps/v1", "ReplicaSet", "envoy-default-6f7d9c"))
	cases := []struct {
		name      string
		configure func(*config.Kubernetes)
		objs      []any
		stream    enrich.Stream
		want      k8s.Workload
	}{
		{
			name:   "pod",
			objs:   []any{gatewayPod},
			stream: enrich.Stream{Peer: peer, NodeID: "envoy-gw-abcde"},
			want: k8s.Workload{Kind: "pod", Namespace: "envoy-gateway-system", Pod: "envoy-default-6f7d9c-abcde", Node: "worker-1",
				OwnerKind: "ReplicaSet", OwnerName: "envoy-default-6f7d9c"},
		},
		{
			name:   "node",
			objs:   []any{node("edge-1", "10.244.9.9")},
			stream: enrich.Stream{Peer: peer, NodeID: "envoy-gw-abcde"},
			want:   k8s.Workload{Kind: "node", Node: "edge-1"},
		},
		{
			name:      "unresolved peer falls back to node.id",
			configure: withPodCIDRs("10.244.0.0/16"),
			stream:    enrich.Stream{Peer: peer, NodeID: "standalone-envoy-1"},
			want:      k8s.Workload{Kind: "unresolved", Pod: "standalone-envoy-1"},
		},
		{
			name:   "external peer falls back to node.id",
			stream: enrich.Stream{Peer: peer, NodeID: "standalone-envoy-1"},
			want:   k8s.Workload{Kind: "external", Pod: "standalone-envoy-1"},
		},
		{
			name:   "missing peer falls back to node.id",
			stream: enrich.Stream{NodeID: "standalone-envoy-1"},
			want:   k8s.Workload{Kind: "none", Pod: "standalone-envoy-1"},
		},
		{
			name:      "unresolved without node.id",
			configure: withPodCIDRs("10.244.0.0/16"),
			stream:    enrich.Stream{Peer: peer},
			want:      k8s.Workload{Kind: "unresolved"},
		},
		{
			name:   "external without node.id",
			stream: enrich.Stream{Peer: peer},
			want:   k8s.Workload{Kind: "external"},
		},
		{
			name: "none without peer or node.id",
			want: k8s.Workload{Kind: "none"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d, _ := newDirectory(t, tc.configure, tc.objs...)
			assertWorkload(t, "gateway", d.Gateway(tc.stream), tc.want)
		})
	}
}

// The Gateway Workload is resolved as of now: a deleted gateway pod's
// tombstone does not match a stream opened after its deletion.
func TestGatewayIgnoresTombstones(t *testing.T) {
	t.Parallel()
	gatewayPod := createdAt(pod("envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1", "10.244.9.9"), epoch.Add(-time.Hour))
	d, clk := newDirectory(t, nil, gatewayPod)
	d.Delete(gatewayPod)
	clk.Step(time.Second)

	assertWorkload(t, "gateway", d.Gateway(enrich.Stream{Peer: netip.MustParseAddr("10.244.9.9"), NodeID: "gw-1"}),
		k8s.Workload{Kind: "external", Pod: "gw-1"})
}
