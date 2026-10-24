package harness

import (
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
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

// kubeWatches records which resources were listed and which have a watch
// registered. The fake clientset drops deletes made between an informer's
// list and its watch, so tests may mutate it only once every listed resource
// is watched.
type kubeWatches struct {
	mu      sync.Mutex
	listed  map[string]bool
	watched map[string]bool
}

func trackKubeWatches(client *fake.Clientset) *kubeWatches {
	w := &kubeWatches{listed: map[string]bool{}, watched: map[string]bool{}}
	client.PrependReactor("list", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		w.mark(w.listed, action.GetResource().Resource)
		return false, nil, nil
	})
	client.PrependWatchReactor("*", func(action k8stesting.Action) (bool, watch.Interface, error) {
		var opts metav1.ListOptions
		if a, ok := action.(k8stesting.WatchActionImpl); ok {
			opts = a.ListOptions
		}
		watcher, err := client.Tracker().Watch(action.GetResource(), action.GetNamespace(), opts)
		if err != nil {
			return true, nil, err
		}
		w.mark(w.watched, action.GetResource().Resource)
		return true, watcher, nil
	})
	return w
}

func (w *kubeWatches) mark(set map[string]bool, resource string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	set[resource] = true
}

func (w *kubeWatches) unwatched() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var missing []string
	for resource := range w.listed {
		if !w.watched[resource] {
			missing = append(missing, resource)
		}
	}
	return missing
}

// awaitKubeWatches waits in real time until every listed resource is watched.
func (h *Harness) awaitKubeWatches(t testing.TB) {
	t.Helper()
	deadline := time.Now().Add(AwaitTimeout)
	for {
		missing := h.kubeWatches.unwatched()
		if len(missing) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s: no watch on %v", AwaitTimeout, missing)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
