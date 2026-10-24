// Package k8s implements Kubernetes Enrichment: it resolves the Downstream,
// Upstream and Gateway Workload of every row from informer caches of Pods,
// Nodes, Namespaces, ReplicaSets and Jobs, plus a per-IP history of pod
// tenures. Lookups are in-memory and never block.
package k8s

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/row"
)

const ipIndex = "ip"

// Workload is the outcome of resolving one address.
type Workload struct {
	Kind      string
	Namespace string
	Pod       string
	Node      string
	OwnerKind string
	OwnerName string

	PodLabels       map[string]string
	NamespaceLabels map[string]string
}

// Enricher resolves workloads from informer caches.
type Enricher struct {
	podCIDRs    []netip.Prefix
	factory     informers.SharedInformerFactory
	pods        cache.SharedIndexInformer
	nodes       cache.SharedIndexInformer
	namespaces  cache.SharedIndexInformer
	replicaSets cache.SharedIndexInformer
	jobs        cache.SharedIndexInformer
	resolutions *prometheus.CounterVec

	clock         clock.WithTicker
	trimPod       cache.TransformFunc
	history       *history
	historySynced cache.InformerSynced
	pruner        sync.WaitGroup
}

// New prepares the informers and registers the metrics. The informers start
// with Start. An address inside one of the pod CIDRs that matches no pod or
// node resolves to `unresolved`. clk ages tombstones.
func New(client kubernetes.Interface, cfg config.Kubernetes, clk clock.WithTicker, reg prometheus.Registerer) *Enricher {
	factory := informers.NewSharedInformerFactory(client, 0)
	e := &Enricher{
		podCIDRs:    cfg.PodPrefixes(),
		factory:     factory,
		pods:        factory.Core().V1().Pods().Informer(),
		nodes:       factory.Core().V1().Nodes().Informer(),
		namespaces:  factory.Core().V1().Namespaces().Informer(),
		replicaSets: factory.Apps().V1().ReplicaSets().Informer(),
		jobs:        factory.Batch().V1().Jobs().Informer(),
		resolutions: newResolutions(),
		clock:       clk,
		trimPod:     trimPod(cfg.PodLabels),
	}
	e.history = newHistory(clk, cfg.TombstoneRetention, e.podWorkload)
	mustSetup(e.pods, e.trimPod, nil)
	e.historySynced = e.trackHistory()
	mustSetup(e.nodes, trimNode, nodeAddresses)
	mustSetup(e.namespaces, trimNamespace(cfg.NamespaceLabels), nil)
	mustSetup(e.replicaSets, trimController, nil)
	mustSetup(e.jobs, trimController, nil)
	e.register(reg)
	return e
}

// mustSetup panics only on programming errors: both calls fail solely once
// the informer has started.
func mustSetup(informer cache.SharedIndexInformer, transform cache.TransformFunc, index cache.IndexFunc) {
	if err := informer.SetTransform(transform); err != nil {
		panic(err)
	}
	if index == nil {
		return
	}
	if err := informer.AddIndexers(cache.Indexers{ipIndex: index}); err != nil {
		panic(err)
	}
}

// trackHistory feeds pod events into the IP history. It reports synced once
// the initial list has been recorded.
func (e *Enricher) trackHistory() cache.InformerSynced {
	registration, err := e.pods.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) { e.history.observe(nil, obj.(*corev1.Pod)) },
		UpdateFunc: func(old, obj any) {
			e.history.observe(old.(*corev1.Pod), obj.(*corev1.Pod))
		},
		DeleteFunc: func(obj any) {
			if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
				obj, _ = e.trimPod(tombstone.Obj)
			}
			if p, ok := obj.(*corev1.Pod); ok {
				e.history.forget(p)
			}
		},
	})
	if err != nil {
		panic(err)
	}
	return registration.HasSynced
}

// Start runs the informers and the tombstone pruner until ctx is done.
func (e *Enricher) Start(ctx context.Context) {
	e.factory.Start(ctx.Done())
	e.pruner.Go(func() {
		ticker := e.clock.NewTicker(pruneInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C():
				e.history.prune()
			}
		}
	})
}

// Shutdown waits for the informers and the pruner to stop after Start's ctx
// is done.
func (e *Enricher) Shutdown() {
	e.factory.Shutdown()
	e.pruner.Wait()
}

// Synced reports whether every informer has completed its initial list and
// the pod list is recorded in the IP history.
func (e *Enricher) Synced() bool {
	return e.pods.HasSynced() && e.nodes.HasSynced() && e.namespaces.HasSynced() &&
		e.replicaSets.HasSynced() && e.jobs.HasSynced() && e.historySynced()
}

// Resolve looks up the workload at addr. start is the entry's start time; a
// pod resolves only if it held addr then. An unknown start means now.
func (e *Enricher) Resolve(addr netip.Addr, start time.Time) Workload {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsUnspecified() {
		return Workload{Kind: row.KindNone}
	}
	if n, ok := e.nodeAt(addr); ok {
		return Workload{Kind: row.KindNode, Node: n.Name}
	}
	if !start.After(time.Unix(0, 0)) {
		start = e.clock.Now()
	}
	if w, ok := e.history.lookup(addr.String(), start); ok {
		return w
	}
	for _, prefix := range e.podCIDRs {
		if prefix.Contains(addr) {
			return Workload{Kind: row.KindUnresolved}
		}
	}
	return Workload{Kind: row.KindExternal}
}

// nodeAt is checked before pods: a host-network pod shares its node's
// address, and the caller is then the node.
func (e *Enricher) nodeAt(addr netip.Addr) (*corev1.Node, bool) {
	objs, _ := e.nodes.GetIndexer().ByIndex(ipIndex, addr.String())
	if len(objs) == 0 {
		return nil, false
	}
	return objs[0].(*corev1.Node), true
}

func podIPs(p *corev1.Pod) []string {
	keys := make([]string, 0, len(p.Status.PodIPs))
	for _, ip := range p.Status.PodIPs {
		keys = appendIPKey(keys, ip.IP)
	}
	return keys
}

func nodeAddresses(obj any) ([]string, error) {
	n := obj.(*corev1.Node)
	keys := make([]string, 0, len(n.Status.Addresses))
	for _, a := range n.Status.Addresses {
		keys = appendIPKey(keys, a.Address)
	}
	return keys, nil
}

// appendIPKey skips non-IP values such as Hostname addresses.
func appendIPKey(keys []string, ip string) []string {
	if a, err := netip.ParseAddr(ip); err == nil {
		keys = append(keys, a.Unmap().String())
	}
	return keys
}

// ForStream resolves the Gateway Workload once per stream from its peer IP.
// A peer that is neither a pod nor a node (e.g. a standalone Envoy) keeps
// its kind and takes the identifier's node.id as the pod name.
func (e *Enricher) ForStream(st enrich.Stream) enrich.StreamEnricher {
	gateway := e.Resolve(st.Peer, time.Time{})
	if gateway.Kind != row.KindPod && gateway.Kind != row.KindNode && st.NodeID != "" {
		gateway.Pod = st.NodeID
	}
	return streamEnricher{e: e, gateway: gateway}
}

type streamEnricher struct {
	e       *Enricher
	gateway Workload
}

// Enrich resolves the Downstream Workload by the Peer Address, never the
// header-derived Client Address, so a spoofed X-Forwarded-For can't
// impersonate a workload.
func (s streamEnricher) Enrich(r *row.Row) {
	d := s.e.Resolve(r.PeerAddress, r.Timestamp)
	u := s.e.Resolve(r.UpstreamAddress, r.Timestamp)
	g := s.gateway
	r.DownstreamKind, r.DownstreamNamespace, r.DownstreamPod, r.DownstreamNode,
		r.DownstreamOwnerKind, r.DownstreamOwnerName, r.DownstreamPodLabels, r.DownstreamNamespaceLabels = d.columns()
	r.UpstreamKind, r.UpstreamNamespace, r.UpstreamPod, r.UpstreamNode,
		r.UpstreamOwnerKind, r.UpstreamOwnerName, r.UpstreamPodLabels, r.UpstreamNamespaceLabels = u.columns()
	r.GatewayKind, r.GatewayNamespace, r.GatewayPod, r.GatewayNode,
		r.GatewayOwnerKind, r.GatewayOwnerName, r.GatewayPodLabels, r.GatewayNamespaceLabels = g.columns()
	s.e.resolutions.WithLabelValues(RoleDownstream, d.Kind).Inc()
	s.e.resolutions.WithLabelValues(RoleUpstream, u.Kind).Inc()
	s.e.resolutions.WithLabelValues(RoleGateway, g.Kind).Inc()
}

// columns lists w in the order of each role's row columns.
func (w Workload) columns() (kind, namespace, pod, node, ownerKind, ownerName string, podLabels, namespaceLabels map[string]string) {
	return w.Kind, w.Namespace, w.Pod, w.Node, w.OwnerKind, w.OwnerName, w.PodLabels, w.NamespaceLabels
}

// trimPod keeps only what resolution needs, bounding cache memory.
func trimPod(allowedLabels []string) cache.TransformFunc {
	return func(obj any) (any, error) {
		p, ok := obj.(*corev1.Pod)
		if !ok {
			return obj, nil
		}
		meta := trimMeta(p.ObjectMeta)
		meta.Labels = allowlisted(p.Labels, allowedLabels)
		return &corev1.Pod{
			ObjectMeta: meta,
			Spec:       corev1.PodSpec{NodeName: p.Spec.NodeName},
			Status:     corev1.PodStatus{Phase: p.Status.Phase, PodIPs: p.Status.PodIPs},
		}, nil
	}
}

func trimNode(obj any) (any, error) {
	n, ok := obj.(*corev1.Node)
	if !ok {
		return obj, nil
	}
	return &corev1.Node{
		ObjectMeta: trimMeta(n.ObjectMeta),
		Status:     corev1.NodeStatus{Addresses: n.Status.Addresses},
	}, nil
}

func trimNamespace(allowedLabels []string) cache.TransformFunc {
	return func(obj any) (any, error) {
		ns, ok := obj.(*corev1.Namespace)
		if !ok {
			return obj, nil
		}
		meta := trimMeta(ns.ObjectMeta)
		meta.Labels = allowlisted(ns.Labels, allowedLabels)
		return &corev1.Namespace{ObjectMeta: meta}, nil
	}
}

func allowlisted(labels map[string]string, allowed []string) map[string]string {
	var kept map[string]string
	for _, key := range allowed {
		if v, ok := labels[key]; ok {
			if kept == nil {
				kept = make(map[string]string, len(allowed))
			}
			kept[key] = v
		}
	}
	return kept
}

// trimController keeps ReplicaSets and Jobs as bare metadata: only their
// owner references matter.
func trimController(obj any) (any, error) {
	switch o := obj.(type) {
	case *appsv1.ReplicaSet:
		return &appsv1.ReplicaSet{ObjectMeta: trimMeta(o.ObjectMeta)}, nil
	case *batchv1.Job:
		return &batchv1.Job{ObjectMeta: trimMeta(o.ObjectMeta)}, nil
	}
	return obj, nil
}

func trimMeta(m metav1.ObjectMeta) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:              m.Name,
		Namespace:         m.Namespace,
		UID:               m.UID,
		CreationTimestamp: m.CreationTimestamp,
		ResourceVersion:   m.ResourceVersion,
		OwnerReferences:   m.OwnerReferences,
		DeletionTimestamp: m.DeletionTimestamp,
	}
}

func (e *Enricher) podWorkload(p *corev1.Pod) Workload {
	w := Workload{Kind: row.KindPod, Namespace: p.Namespace, Pod: p.Name, Node: p.Spec.NodeName, PodLabels: p.Labels}
	w.OwnerKind, w.OwnerName = e.owner(p)
	if obj, ok, _ := e.namespaces.GetStore().GetByKey(p.Namespace); ok {
		w.NamespaceLabels = obj.(*corev1.Namespace).Labels
	}
	return w
}
