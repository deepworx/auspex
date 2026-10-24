package chart

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestDefaultResources(t *testing.T) {
	res := deployment(t, render(t, requiredValues)).Spec.Template.Spec.Containers[0].Resources

	assertQuantity(t, "cpu request", res.Requests, corev1.ResourceCPU, "500m")
	assertQuantity(t, "memory request", res.Requests, corev1.ResourceMemory, "512Mi")
	assertQuantity(t, "memory limit", res.Limits, corev1.ResourceMemory, "1Gi")
	if _, ok := res.Limits[corev1.ResourceCPU]; ok {
		t.Errorf("cpu limit = %v, want none", res.Limits.Cpu())
	}
}

func TestGOMEMLIMITIsNinetyPercentOfTheMemoryLimit(t *testing.T) {
	for limit, want := range map[string]string{
		"1Gi":   "966367641",
		"1536M": "1382400000",
		"640Mi": "603979776",
	} {
		t.Run(limit, func(t *testing.T) {
			container := deployment(t, render(t, requiredValues, `
resources:
  limits:
    memory: `+limit+"\n")).Spec.Template.Spec.Containers[0]
			assertEqual(t, "GOMEMLIMIT", env(container, "GOMEMLIMIT"), want)
		})
	}
}

func TestGOMEMLIMITIsUnsetWithoutMemoryLimit(t *testing.T) {
	container := deployment(t, render(t, requiredValues, `
resources:
  limits: null
`)).Spec.Template.Spec.Containers[0]
	for _, e := range container.Env {
		if e.Name == "GOMEMLIMIT" {
			t.Errorf("GOMEMLIMIT = %q without a memory limit", e.Value)
		}
	}
}

func TestPodIsHardened(t *testing.T) {
	pod := deployment(t, render(t, requiredValues)).Spec.Template.Spec
	podSec, sec := pod.SecurityContext, pod.Containers[0].SecurityContext

	if podSec == nil || podSec.RunAsNonRoot == nil || !*podSec.RunAsNonRoot {
		t.Error("pod runAsNonRoot is not true")
	}
	if podSec == nil || podSec.RunAsUser == nil || *podSec.RunAsUser == 0 {
		t.Error("pod runAsUser is unset or root")
	}
	if podSec == nil || podSec.SeccompProfile == nil || podSec.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Error("pod seccompProfile is not RuntimeDefault")
	}
	if sec == nil {
		t.Fatal("container has no securityContext")
	}
	if sec.ReadOnlyRootFilesystem == nil || !*sec.ReadOnlyRootFilesystem {
		t.Error("readOnlyRootFilesystem is not true")
	}
	if sec.AllowPrivilegeEscalation == nil || *sec.AllowPrivilegeEscalation {
		t.Error("allowPrivilegeEscalation is not false")
	}
	if sec.Capabilities == nil || len(sec.Capabilities.Add) > 0 ||
		len(sec.Capabilities.Drop) != 1 || sec.Capabilities.Drop[0] != "ALL" {
		t.Errorf("capabilities = %+v, want drop [ALL] and no add", sec.Capabilities)
	}
	if sec.Privileged != nil && *sec.Privileged {
		t.Error("container is privileged")
	}
}

func TestProbesUseTheAdminEndpoints(t *testing.T) {
	container := deployment(t, render(t, requiredValues)).Spec.Template.Spec.Containers[0]

	assertHTTPProbe(t, "readiness", container.ReadinessProbe, "/readyz")
	assertHTTPProbe(t, "liveness", container.LivenessProbe, "/healthz")
}

func assertHTTPProbe(t *testing.T, name string, probe *corev1.Probe, path string) {
	t.Helper()
	if probe == nil || probe.HTTPGet == nil {
		t.Fatalf("%s probe is not an HTTP probe: %+v", name, probe)
	}
	assertEqual(t, name+" path", probe.HTTPGet.Path, path)
	assertEqual(t, name+" port", probe.HTTPGet.Port, intstr.FromString("admin"))
}

func assertQuantity(t *testing.T, name string, list corev1.ResourceList, key corev1.ResourceName, want string) {
	t.Helper()
	got, ok := list[key]
	if !ok {
		t.Errorf("%s is unset, want %s", name, want)
		return
	}
	if got.Cmp(resource.MustParse(want)) != 0 {
		t.Errorf("%s = %s, want %s", name, got.String(), want)
	}
}

func env(c corev1.Container, name string) string {
	for _, e := range c.Env {
		if e.Name == name {
			return e.Value
		}
	}
	return ""
}
