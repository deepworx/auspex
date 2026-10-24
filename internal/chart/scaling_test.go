package chart

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestAutoscalingByDefault(t *testing.T) {
	m := render(t, requiredValues)
	var hpa autoscalingv2.HorizontalPodAutoscaler
	m.get(t, "HorizontalPodAutoscaler/auspex", &hpa)

	assertEqual(t, "scaleTargetRef", hpa.Spec.ScaleTargetRef, autoscalingv2.CrossVersionObjectReference{
		APIVersion: "apps/v1", Kind: "Deployment", Name: "auspex",
	})
	if hpa.Spec.MinReplicas == nil || *hpa.Spec.MinReplicas != 2 {
		t.Errorf("minReplicas = %v, want 2", hpa.Spec.MinReplicas)
	}
	if len(hpa.Spec.Metrics) != 1 {
		t.Fatalf("metrics = %+v, want one CPU metric", hpa.Spec.Metrics)
	}
	metric := hpa.Spec.Metrics[0]
	if metric.Resource == nil || metric.Resource.Name != corev1.ResourceCPU ||
		metric.Resource.Target.AverageUtilization == nil || *metric.Resource.Target.AverageUtilization != 70 {
		t.Errorf("metric = %+v, want CPU utilization 70%%", metric)
	}
	if replicas := deployment(t, m).Spec.Replicas; replicas != nil {
		t.Errorf("Deployment replicas = %d, want unset so the HPA owns it", *replicas)
	}
}

func TestFixedReplicasWithoutAutoscaling(t *testing.T) {
	m := render(t, requiredValues, `
autoscaling:
  enabled: false
replicaCount: 3
`)
	if m.has("HorizontalPodAutoscaler/auspex") {
		t.Error("HPA rendered although autoscaling is disabled")
	}
	if replicas := deployment(t, m).Spec.Replicas; replicas == nil || *replicas != 3 {
		t.Errorf("Deployment replicas = %v, want 3", replicas)
	}
}

func TestPodDisruptionBudget(t *testing.T) {
	m := render(t, requiredValues)
	var pdb policyv1.PodDisruptionBudget
	m.get(t, "PodDisruptionBudget/auspex", &pdb)

	if pdb.Spec.MaxUnavailable == nil || *pdb.Spec.MaxUnavailable != intstr.FromInt32(1) {
		t.Errorf("maxUnavailable = %v, want 1", pdb.Spec.MaxUnavailable)
	}
	if pdb.Spec.MinAvailable != nil {
		t.Errorf("minAvailable = %v, want unset", pdb.Spec.MinAvailable)
	}
	labels := deployment(t, m).Spec.Template.Labels
	for k, v := range pdb.Spec.Selector.MatchLabels {
		if labels[k] != v {
			t.Errorf("pod label %s = %q, PDB selects %q", k, labels[k], v)
		}
	}
}

func TestRollout(t *testing.T) {
	d := deployment(t, render(t, requiredValues))

	assertEqual(t, "strategy", d.Spec.Strategy.Type, appsv1.RollingUpdateDeploymentStrategyType)
	rolling := d.Spec.Strategy.RollingUpdate
	if rolling == nil || *rolling.MaxSurge != intstr.FromInt32(1) || *rolling.MaxUnavailable != intstr.FromInt32(0) {
		t.Errorf("rollingUpdate = %+v, want maxSurge 1, maxUnavailable 0", rolling)
	}
	pod := d.Spec.Template.Spec
	if pod.TerminationGracePeriodSeconds == nil || *pod.TerminationGracePeriodSeconds != 30 {
		t.Errorf("terminationGracePeriodSeconds = %v, want 30", pod.TerminationGracePeriodSeconds)
	}
	lifecycle := pod.Containers[0].Lifecycle
	if lifecycle == nil || lifecycle.PreStop == nil || lifecycle.PreStop.Sleep == nil || lifecycle.PreStop.Sleep.Seconds != 5 {
		t.Errorf("preStop = %+v, want a 5 s sleep", lifecycle)
	}
}
