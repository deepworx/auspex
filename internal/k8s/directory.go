package k8s

import (
	"context"
	"net/netip"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// Directory is the Workload Directory: fed Pods, Nodes, Namespaces,
// ReplicaSets and Jobs, it resolves an address at an entry's start time to
// the workload behind it. Lookups are in-memory and never block.
type Directory struct {
	podCIDRs      []netip.Prefix
	clock         clock.WithTicker
	trimPod       cache.TransformFunc
	trimNamespace cache.TransformFunc

	// podsMu serialises pod events, so each is observed against the
	// version it replaces.
	podsMu      sync.Mutex
	pods        cache.Store
	nodes       cache.Indexer
	namespaces  cache.Store
	replicaSets cache.Store
	jobs        cache.Store
	history     *history
}

// NewDirectory returns an empty Directory. An address inside one of the pod
// CIDRs that matches no pod or node resolves to `unresolved`. clk ages and
// prunes tombstones.
func NewDirectory(cfg config.Kubernetes, clk clock.WithTicker) *Directory {
	d := &Directory{
		podCIDRs:      cfg.PodPrefixes(),
		clock:         clk,
		trimPod:       trimPod(cfg.PodLabels),
		trimNamespace: trimNamespace(cfg.NamespaceLabels),
		pods:          cache.NewStore(cache.MetaNamespaceKeyFunc),
		nodes:         cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{ipIndex: nodeAddresses}),
		namespaces:    cache.NewStore(cache.MetaNamespaceKeyFunc),
		replicaSets:   cache.NewStore(cache.MetaNamespaceKeyFunc),
		jobs:          cache.NewStore(cache.MetaNamespaceKeyFunc),
	}
	d.history = newHistory(clk, cfg.TombstoneRetention, d.podWorkload)
	return d
}

// Upsert records the current state of a Pod, Node, Namespace, ReplicaSet or
// Job. Other objects are ignored.
func (d *Directory) Upsert(obj any) {
	trimmed, _ := d.trim(obj)
	d.apply(trimmed)
}

// apply is Upsert for objects already trimmed, as informers deliver them.
func (d *Directory) apply(obj any) {
	if p, ok := obj.(*corev1.Pod); ok {
		d.podsMu.Lock()
		defer d.podsMu.Unlock()
		old, _, _ := d.pods.Get(p)
		_ = d.pods.Update(p)
		previous, _ := old.(*corev1.Pod)
		d.history.observe(previous, p)
		return
	}
	if store := d.storeOf(obj); store != nil {
		_ = store.Update(obj)
	}
}

// Delete removes an object, also when its final state is unknown. A deleted
// pod still resolves for entries that started before, until the tombstone
// retention has passed.
func (d *Directory) Delete(obj any) {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	obj, _ = d.trim(obj)
	if p, ok := obj.(*corev1.Pod); ok {
		d.podsMu.Lock()
		defer d.podsMu.Unlock()
		_ = d.pods.Delete(p)
		d.history.forget(p)
		return
	}
	if store := d.storeOf(obj); store != nil {
		_ = store.Delete(obj)
	}
}

func (d *Directory) storeOf(obj any) cache.Store {
	switch obj.(type) {
	case *corev1.Node:
		return d.nodes
	case *corev1.Namespace:
		return d.namespaces
	case *appsv1.ReplicaSet:
		return d.replicaSets
	case *batchv1.Job:
		return d.jobs
	}
	return nil
}

// pruneTombstones releases expired tombstones every pruneInterval until ctx
// is done. Expired tombstones never resolve; pruning only frees them.
func (d *Directory) pruneTombstones(ctx context.Context) {
	ticker := d.clock.NewTicker(pruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C():
			d.history.prune()
		}
	}
}

// Resolve looks up the workload at addr. start is the entry's start time; a
// pod resolves only if it held addr then. An unknown start means now.
func (d *Directory) Resolve(addr netip.Addr, start time.Time) Workload {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsUnspecified() {
		return Workload{Kind: row.KindNone}
	}
	if n, ok := d.nodeAt(addr); ok {
		return Workload{Kind: row.KindNode, Node: n.Name}
	}
	if !start.After(time.Unix(0, 0)) {
		start = d.clock.Now()
	}
	if w, ok := d.history.lookup(addr.String(), start); ok {
		return w
	}
	for _, prefix := range d.podCIDRs {
		if prefix.Contains(addr) {
			return Workload{Kind: row.KindUnresolved}
		}
	}
	return Workload{Kind: row.KindExternal}
}

// Gateway resolves the Gateway Workload from the stream's peer IP. A peer
// that is neither a pod nor a node (e.g. a standalone Envoy) keeps its kind
// and takes the identifier's node.id as the pod name.
func (d *Directory) Gateway(st enrich.Stream) Workload {
	gateway := d.Resolve(st.Peer, time.Time{})
	if gateway.Kind != row.KindPod && gateway.Kind != row.KindNode && st.NodeID != "" {
		gateway.Pod = st.NodeID
	}
	return gateway
}

// nodeAt is checked before pods: a host-network pod shares its node's
// address, and the caller is then the node.
func (d *Directory) nodeAt(addr netip.Addr) (*corev1.Node, bool) {
	objs, _ := d.nodes.ByIndex(ipIndex, addr.String())
	if len(objs) == 0 {
		return nil, false
	}
	return objs[0].(*corev1.Node), true
}

func (d *Directory) podWorkload(p *corev1.Pod) Workload {
	w := Workload{Kind: row.KindPod, Namespace: p.Namespace, Pod: p.Name, Node: p.Spec.NodeName, PodLabels: p.Labels}
	w.OwnerKind, w.OwnerName = d.owner(p)
	if obj, ok, _ := d.namespaces.GetByKey(p.Namespace); ok {
		w.NamespaceLabels = obj.(*corev1.Namespace).Labels
	}
	return w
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

// trim keeps only what resolution needs, bounding memory.
func (d *Directory) trim(obj any) (any, error) {
	switch o := obj.(type) {
	case *corev1.Pod:
		return d.trimPod(o)
	case *corev1.Node:
		return trimNode(o)
	case *corev1.Namespace:
		return d.trimNamespace(o)
	}
	return trimController(obj)
}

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
