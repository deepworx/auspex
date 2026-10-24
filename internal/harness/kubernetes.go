package harness

import (
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// WithKubeObjects seeds the fake Kubernetes clientset before the service
// starts, so its informers see the objects on their initial sync.
func WithKubeObjects(objects ...runtime.Object) Option {
	return func(s *settings) { s.kubeObjects = append(s.kubeObjects, objects...) }
}

// WithKubeSyncGate holds every list against the fake clientset until gate is
// closed, so the informers stay unsynced until then. New does not wait for
// readiness with a gate set.
func WithKubeSyncGate(gate <-chan struct{}) Option {
	return func(s *settings) { s.kubeGate = gate }
}

func gateKubeLists(client *fake.Clientset, gate <-chan struct{}) {
	client.PrependReactor("list", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		<-gate
		return false, nil, nil
	})
}
