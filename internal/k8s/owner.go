package k8s

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/cache"
)

// maxOwnerDepth guards against ownership cycles.
const maxOwnerDepth = 8

var (
	replicaSetKind = schema.GroupKind{Group: "apps", Kind: "ReplicaSet"}
	jobKind        = schema.GroupKind{Group: "batch", Kind: "Job"}
)

// owner walks the controller chain through cached ReplicaSets and Jobs. It
// stops at the first owner Auspex does not watch (Deployment, CronJob,
// StatefulSet, DaemonSet, custom resources, Node for static pods) or that is
// missing from the cache.
func (e *Enricher) owner(p *corev1.Pod) (kind, name string) {
	ref := metav1.GetControllerOfNoCopy(p)
	for range maxOwnerDepth {
		if ref == nil {
			return kind, name
		}
		kind, name = ref.Kind, ref.Name
		next, ok := e.watchedOwner(ref, p.Namespace)
		if !ok {
			return kind, name
		}
		ref = metav1.GetControllerOfNoCopy(next)
	}
	return kind, name
}

func (e *Enricher) watchedOwner(ref *metav1.OwnerReference, namespace string) (metav1.Object, bool) {
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	if err != nil {
		return nil, false
	}
	var store cache.Store
	switch gv.WithKind(ref.Kind).GroupKind() {
	case replicaSetKind:
		store = e.replicaSets.GetStore()
	case jobKind:
		store = e.jobs.GetStore()
	default:
		return nil, false
	}
	obj, ok, _ := store.GetByKey(namespace + "/" + ref.Name)
	if !ok {
		return nil, false
	}
	return obj.(metav1.Object), true
}
