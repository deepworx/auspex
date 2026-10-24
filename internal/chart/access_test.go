package chart

import (
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestServiceExposesGRPCAndAdminPorts(t *testing.T) {
	m := render(t, requiredValues)
	var svc corev1.Service
	m.get(t, "Service/auspex", &svc)

	assertEqual(t, "type", svc.Spec.Type, corev1.ServiceTypeClusterIP)
	ports := map[string]corev1.ServicePort{}
	for _, p := range svc.Spec.Ports {
		ports[p.Name] = p
	}
	grpc, admin := ports["grpc"], ports["admin"]
	assertEqual(t, "grpc port", grpc.Port, 8080)
	assertEqual(t, "grpc targetPort", grpc.TargetPort, intstr.FromString("grpc"))
	if grpc.AppProtocol == nil || *grpc.AppProtocol != "grpc" {
		t.Errorf("grpc appProtocol = %v, want grpc", grpc.AppProtocol)
	}
	assertEqual(t, "admin port", admin.Port, 8081)
	assertEqual(t, "admin targetPort", admin.TargetPort, intstr.FromString("admin"))

	container := deployment(t, m).Spec.Template.Spec.Containers[0]
	containerPorts := map[string]int32{}
	for _, p := range container.Ports {
		containerPorts[p.Name] = p.ContainerPort
	}
	assertEqual(t, "container grpc port", containerPorts["grpc"], 8080)
	assertEqual(t, "container admin port", containerPorts["admin"], 8081)
}

func TestServiceSelectsThePods(t *testing.T) {
	m := render(t, requiredValues)
	var svc corev1.Service
	m.get(t, "Service/auspex", &svc)
	labels := deployment(t, m).Spec.Template.Labels

	for k, v := range svc.Spec.Selector {
		if labels[k] != v {
			t.Errorf("pod label %s = %q, Service selects %q", k, labels[k], v)
		}
	}
}

func TestServiceIsNamedAuspexRegardlessOfReleaseName(t *testing.T) {
	m := renderRelease(t, "edge", requiredValues, "fullnameOverride: access-logs\n")
	if !m.has("Service/auspex") {
		t.Errorf("no Service/auspex; have %v", m.keys())
	}
}

func TestServiceNameIsConfigurable(t *testing.T) {
	m := render(t, requiredValues, "service:\n  name: access-logs\n")
	if !m.has("Service/access-logs") {
		t.Errorf("no Service/access-logs; have %v", m.keys())
	}
}

func TestClusterRoleIsReadOnlyOnEnrichmentResources(t *testing.T) {
	m := render(t, requiredValues)
	var role rbacv1.ClusterRole
	m.get(t, "ClusterRole/auspex", &role)

	var got []string
	for _, rule := range role.Rules {
		verbs := slices.Clone(rule.Verbs)
		slices.Sort(verbs)
		if len(rule.NonResourceURLs) > 0 || len(rule.ResourceNames) > 0 {
			t.Errorf("unexpected rule %+v", rule)
		}
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				got = append(got, group+"/"+resource+":"+strings.Join(verbs, ","))
			}
		}
	}
	slices.Sort(got)
	want := []string{
		"/namespaces:get,list,watch",
		"/nodes:get,list,watch",
		"/pods:get,list,watch",
		"apps/replicasets:get,list,watch",
		"batch/jobs:get,list,watch",
	}
	if !slices.Equal(got, want) {
		t.Errorf("ClusterRole grants %v, want exactly %v", got, want)
	}
}

func TestClusterRoleIsBoundToThePodServiceAccount(t *testing.T) {
	m := render(t, requiredValues)
	var binding rbacv1.ClusterRoleBinding
	m.get(t, "ClusterRoleBinding/auspex", &binding)
	pod := deployment(t, m).Spec.Template.Spec

	assertEqual(t, "roleRef", binding.RoleRef, rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "auspex"})
	want := rbacv1.Subject{Kind: "ServiceAccount", Name: pod.ServiceAccountName, Namespace: "observability"}
	if len(binding.Subjects) != 1 || binding.Subjects[0] != want {
		t.Errorf("subjects = %+v, want [%+v]", binding.Subjects, want)
	}
	if !m.has("ServiceAccount/" + pod.ServiceAccountName) {
		t.Errorf("ServiceAccount %q not rendered", pod.ServiceAccountName)
	}
}

func TestRBACAndServiceAccountCanBeDisabled(t *testing.T) {
	m := render(t, requiredValues, `
rbac:
  create: false
serviceAccount:
  create: false
  name: provided
`)
	for _, key := range []string{"ClusterRole/auspex", "ClusterRoleBinding/auspex", "ServiceAccount/auspex"} {
		if m.has(key) {
			t.Errorf("%s rendered although disabled", key)
		}
	}
	assertEqual(t, "serviceAccountName", deployment(t, m).Spec.Template.Spec.ServiceAccountName, "provided")
}
