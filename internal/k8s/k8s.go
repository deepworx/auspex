// Package k8s implements Kubernetes Enrichment. A Workload Directory resolves
// the Downstream, Upstream and Gateway Workload of every row; informers on
// Pods, Nodes, Namespaces, ReplicaSets and Jobs feed it.
package k8s

import (
	"context"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/row"
)

// Enricher writes each row's workload columns from a Directory fed by
// informers.
type Enricher struct {
	directory   *Directory
	feed        *informerFeed
	resolutions *prometheus.CounterVec
	pruner      sync.WaitGroup
}

// New prepares the informers and registers the metrics. The informers start
// with Start. clk ages and prunes tombstones.
func New(client kubernetes.Interface, cfg config.Kubernetes, clk clock.WithTicker, reg prometheus.Registerer) *Enricher {
	d := NewDirectory(cfg, clk)
	e := newEnricher(d, reg)
	e.feed = newInformerFeed(client, d, reg)
	return e
}

func newEnricher(d *Directory, reg prometheus.Registerer) *Enricher {
	registerTombstones(reg, d)
	return &Enricher{directory: d, resolutions: newResolutions(reg)}
}

// Start runs the informers and the Directory's tombstone pruner until ctx is
// done.
func (e *Enricher) Start(ctx context.Context) {
	e.feed.start(ctx)
	e.pruner.Go(func() { e.directory.pruneTombstones(ctx) })
}

// Shutdown waits for the informers and the pruner to stop after Start's ctx
// is done.
func (e *Enricher) Shutdown() {
	e.feed.shutdown()
	e.pruner.Wait()
}

// Synced reports whether every informer's initial list has reached the
// Directory.
func (e *Enricher) Synced() bool { return e.feed.hasSynced() }

// ForStream resolves the Gateway Workload once per stream.
func (e *Enricher) ForStream(st enrich.Stream) enrich.StreamEnricher {
	return streamEnricher{e: e, gateway: e.directory.Gateway(st)}
}

type streamEnricher struct {
	e       *Enricher
	gateway Workload
}

// Enrich resolves the Downstream Workload by the Peer Address, never the
// header-derived Client Address, so a spoofed X-Forwarded-For can't
// impersonate a workload.
func (s streamEnricher) Enrich(r *row.Row) {
	d := s.e.directory.Resolve(r.PeerAddress, r.Timestamp)
	u := s.e.directory.Resolve(r.UpstreamAddress, r.Timestamp)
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
