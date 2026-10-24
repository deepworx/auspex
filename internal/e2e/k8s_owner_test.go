package e2e

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deepworx/auspex/internal/harness"
)

func controller(apiVersion, kind, name string) []metav1.OwnerReference {
	return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: name, Controller: new(true)}}
}

func ownedPod(p *corev1.Pod, owners []metav1.OwnerReference) *corev1.Pod {
	p.OwnerReferences = owners
	return p
}

func replicaSet(namespace, name string, owners []metav1.OwnerReference) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, OwnerReferences: owners}}
}

func job(namespace, name string, owners []metav1.OwnerReference) *batchv1.Job {
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, OwnerReferences: owners}}
}

func TestWorkloadOwnerIsTopMostWatchedController(t *testing.T) {
	t.Parallel()
	notController := []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "not-a-controller"}}
	h := harness.New(t, harness.WithKubeObjects(
		replicaSet("shop", "frontend-7d9c", controller("apps/v1", "Deployment", "frontend")),
		ownedPod(pod("shop", "frontend-7d9c-abcde", "worker-1", "10.244.1.1"), controller("apps/v1", "ReplicaSet", "frontend-7d9c")),
		job("ops", "backup-29000000", controller("batch/v1", "CronJob", "backup")),
		ownedPod(pod("ops", "backup-29000000-xk2p9", "worker-1", "10.244.1.2"), controller("batch/v1", "Job", "backup-29000000")),
		job("ops", "migrate", nil),
		ownedPod(pod("ops", "migrate-q8z7v", "worker-1", "10.244.1.3"), controller("batch/v1", "Job", "migrate")),
		ownedPod(pod("data", "postgres-0", "worker-1", "10.244.1.4"), controller("apps/v1", "StatefulSet", "postgres")),
		ownedPod(pod("data", "pg-cluster-1", "worker-1", "10.244.1.5"), controller("postgresql.cnpg.io/v1", "Cluster", "pg-cluster")),
		ownedPod(pod("kube-system", "kube-apiserver-worker-1", "worker-1", "10.244.1.6"), controller("v1", "Node", "worker-1")),
		ownedPod(pod("shop", "orphan-rs-pod", "worker-1", "10.244.1.7"), controller("apps/v1", "ReplicaSet", "gone-5f6b")),
		ownedPod(pod("shop", "debug", "worker-1", "10.244.1.8"), notController),
	))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-1"})

	stream.SendHTTP(t,
		entry("", "10.244.1.1"), entry("", "10.244.1.2"), entry("", "10.244.1.3"), entry("", "10.244.1.4"),
		entry("", "10.244.1.5"), entry("", "10.244.1.6"), entry("", "10.244.1.7"), entry("", "10.244.1.8"),
	)

	h.AwaitCount(t, 8, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	got := h.ClickHouse.QueryStrings(t, `
		SELECT concat(upstream_pod, ' ', upstream_owner_kind, '/', upstream_owner_name)
		FROM auspex.access_logs WHERE cluster = ? ORDER BY upstream_pod`, h.Cluster)
	want := []string{
		"backup-29000000-xk2p9 CronJob/backup",
		"debug /",
		"frontend-7d9c-abcde Deployment/frontend",
		"kube-apiserver-worker-1 Node/worker-1",
		"migrate-q8z7v Job/migrate",
		"orphan-rs-pod ReplicaSet/gone-5f6b",
		"pg-cluster-1 Cluster/pg-cluster",
		"postgres-0 StatefulSet/postgres",
	}
	assertEqual(t, "owners", strings.Join(got, "\n"), strings.Join(want, "\n"))
}

func TestWorkloadOwnerIsRecordedForEveryRole(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithKubeObjects(
		ownedPod(pod("shop", "frontend-0", "worker-1", "10.244.1.1"), controller("apps/v1", "StatefulSet", "frontend")),
		ownedPod(pod("payments", "api-0", "worker-1", "10.244.1.2"), controller("apps/v1", "StatefulSet", "api")),
		replicaSet("envoy-gateway-system", "envoy-default-6f7d9c", controller("apps/v1", "Deployment", "envoy-default")),
		ownedPod(pod("envoy-gateway-system", "envoy-default-6f7d9c-abcde", "worker-1", "127.0.0.1"),
			controller("apps/v1", "ReplicaSet", "envoy-default-6f7d9c")),
	))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "envoy-default-6f7d9c-abcde"})

	stream.SendHTTP(t, entry("10.244.1.1", "10.244.1.2"))

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	got := h.ClickHouse.QueryStrings(t, `
		SELECT arrayJoin([
			concat(downstream_owner_kind, '/', downstream_owner_name),
			concat(upstream_owner_kind, '/', upstream_owner_name),
			concat(gateway_owner_kind, '/', gateway_owner_name)])
		FROM auspex.access_logs WHERE cluster = ?`, h.Cluster)
	assertEqual(t, "owners", strings.Join(got, ","), "StatefulSet/frontend,StatefulSet/api,Deployment/envoy-default")
}
