package chart

import (
	"strings"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
)

const proxyPeer = `
networkPolicy:
  enabled: true
  als:
    from:
      - namespaceSelector:
          matchLabels:
            kubernetes.io/metadata.name: gateway-system
        podSelector:
          matchLabels:
            app.kubernetes.io/component: proxy
`

func TestNetworkPolicyIsOffByDefault(t *testing.T) {
	if m := render(t, requiredValues); m.has("NetworkPolicy/auspex") {
		t.Error("NetworkPolicy rendered by default")
	}
}

func TestNetworkPolicyRequiresALSPeers(t *testing.T) {
	out := renderError(t, requiredValues, `
networkPolicy:
  enabled: true
`)
	if !strings.Contains(out, "networkPolicy.als.from") {
		t.Errorf("error does not name networkPolicy.als.from:\n%s", out)
	}
}

func TestNetworkPolicyRestrictsOnlyTheALSPort(t *testing.T) {
	m := render(t, requiredValues, proxyPeer)
	var np networkingv1.NetworkPolicy
	m.get(t, "NetworkPolicy/auspex", &np)

	if len(np.Spec.PolicyTypes) != 1 || np.Spec.PolicyTypes[0] != networkingv1.PolicyTypeIngress {
		t.Errorf("policyTypes = %v, want [Ingress]", np.Spec.PolicyTypes)
	}
	pod := deployment(t, m).Spec.Template
	for k, v := range np.Spec.PodSelector.MatchLabels {
		if pod.Labels[k] != v {
			t.Errorf("podSelector %s=%s does not select the Auspex pods", k, v)
		}
	}

	als, admin := ingressFor(np, 8080), ingressFor(np, 8081)
	if als == nil || len(als.From) != 1 ||
		als.From[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "gateway-system" ||
		als.From[0].PodSelector.MatchLabels["app.kubernetes.io/component"] != "proxy" {
		t.Errorf("ALS port rule = %+v, want only the configured peer", als)
	}
	if admin == nil || len(admin.From) != 0 {
		t.Errorf("admin port rule = %+v, want unrestricted", admin)
	}
}

func TestNetworkPolicyAdminPeersAreConfigurable(t *testing.T) {
	m := render(t, requiredValues, proxyPeer, `
networkPolicy:
  admin:
    from:
      - namespaceSelector:
          matchLabels:
            kubernetes.io/metadata.name: monitoring
`)
	var np networkingv1.NetworkPolicy
	m.get(t, "NetworkPolicy/auspex", &np)

	admin := ingressFor(np, 8081)
	if admin == nil || len(admin.From) != 1 ||
		admin.From[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "monitoring" {
		t.Errorf("admin port rule = %+v, want the monitoring namespace only", admin)
	}
}

func ingressFor(np networkingv1.NetworkPolicy, port int32) *networkingv1.NetworkPolicyIngressRule {
	var found *networkingv1.NetworkPolicyIngressRule
	for i, rule := range np.Spec.Ingress {
		for _, p := range rule.Ports {
			if p.Port != nil && p.Port.IntVal == port {
				if found != nil {
					return nil
				}
				found = &np.Spec.Ingress[i]
			}
		}
	}
	return found
}
