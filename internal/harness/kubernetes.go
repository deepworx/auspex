package harness

import "k8s.io/apimachinery/pkg/runtime"

// WithKubeObjects seeds the fake Kubernetes clientset before the service
// starts, so its informers see the objects on their initial sync.
func WithKubeObjects(objects ...runtime.Object) Option {
	return func(s *settings) { s.kubeObjects = append(s.kubeObjects, objects...) }
}
