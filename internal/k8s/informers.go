package k8s

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// informerFeed feeds a Directory from informers on the API server.
type informerFeed struct {
	directory *Directory
	factory   informers.SharedInformerFactory
	synced    []cache.InformerSynced
}

func newInformerFeed(client kubernetes.Interface, d *Directory, reg prometheus.Registerer) *informerFeed {
	factory := informers.NewSharedInformerFactory(client, 0)
	f := &informerFeed{directory: d, factory: factory}
	byResource := map[string]cache.SharedIndexInformer{
		"pods":        factory.Core().V1().Pods().Informer(),
		"nodes":       factory.Core().V1().Nodes().Informer(),
		"namespaces":  factory.Core().V1().Namespaces().Informer(),
		"replicasets": factory.Apps().V1().ReplicaSets().Informer(),
		"jobs":        factory.Batch().V1().Jobs().Informer(),
	}
	for _, informer := range byResource {
		f.synced = append(f.synced, f.feed(informer))
	}
	registerInformers(reg, byResource)
	return f
}

// feed trims objects as they enter the informer's cache and forwards every
// event. It panics only on programming errors: setup fails solely once the
// informer has started. The returned func reports synced once the initial
// list has reached the Directory.
func (f *informerFeed) feed(informer cache.SharedIndexInformer) cache.InformerSynced {
	if err := informer.SetTransform(f.directory.trim); err != nil {
		panic(err)
	}
	registration, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    f.directory.apply,
		UpdateFunc: func(_, obj any) { f.directory.apply(obj) },
		DeleteFunc: f.directory.Delete,
	})
	if err != nil {
		panic(err)
	}
	return registration.HasSynced
}

func (f *informerFeed) start(ctx context.Context) { f.factory.Start(ctx.Done()) }

func (f *informerFeed) shutdown() { f.factory.Shutdown() }

func (f *informerFeed) hasSynced() bool {
	for _, synced := range f.synced {
		if !synced() {
			return false
		}
	}
	return true
}
