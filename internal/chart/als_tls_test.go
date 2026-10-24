package chart

import (
	"slices"
	"strings"
	"testing"
)

func TestALSTLSIsOffByDefault(t *testing.T) {
	m := render(t, requiredValues)
	tls := renderedConfig(t, m).ALS.TLS

	assertEqual(t, "als.tls.cert_file", tls.CertFile, "")
	assertEqual(t, "als.tls.key_file", tls.KeyFile, "")
	for key := range m {
		if strings.HasPrefix(key, "Certificate/") {
			t.Errorf("%s rendered with als.tls.mode none", key)
		}
	}
}

func TestALSTLSFromExistingSecret(t *testing.T) {
	m := render(t, requiredValues, `
als:
  tls:
    mode: existingSecret
    secretName: auspex-als-cert
`)
	assertALSCertMounted(t, m, "auspex-als-cert")
}

func TestALSTLSExistingSecretRequiresSecretName(t *testing.T) {
	out := renderError(t, requiredValues, `
als:
  tls:
    mode: existingSecret
`)
	if !strings.Contains(out, "als.tls.secretName") {
		t.Errorf("error does not name als.tls.secretName:\n%s", out)
	}
}

func TestALSTLSUnknownModeFails(t *testing.T) {
	out := renderError(t, requiredValues, `
als:
  tls:
    mode: mtls
`)
	if !strings.Contains(out, "als.tls.mode") {
		t.Errorf("error does not name als.tls.mode:\n%s", out)
	}
}

func TestALSTLSFromCertManager(t *testing.T) {
	m := render(t, requiredValues, `
als:
  tls:
    mode: certManager
    certManager:
      issuerRef:
        name: internal-ca
        kind: ClusterIssuer
      duration: 2160h
      renewBefore: 360h
`)
	var cert certificate
	m.get(t, "Certificate/auspex-als-tls", &cert)

	assertEqual(t, "apiVersion", cert.APIVersion, "cert-manager.io/v1")
	assertEqual(t, "namespace", cert.Metadata.Namespace, "observability")
	assertEqual(t, "secretName", cert.Spec.SecretName, "auspex-als-tls")
	assertEqual(t, "issuerRef.name", cert.Spec.IssuerRef.Name, "internal-ca")
	assertEqual(t, "issuerRef.kind", cert.Spec.IssuerRef.Kind, "ClusterIssuer")
	assertEqual(t, "duration", cert.Spec.Duration, "2160h")
	assertEqual(t, "renewBefore", cert.Spec.RenewBefore, "360h")
	for _, name := range []string{
		"auspex",
		"auspex.observability",
		"auspex.observability.svc",
		"auspex.observability.svc.cluster.local",
	} {
		if !slices.Contains(cert.Spec.DNSNames, name) {
			t.Errorf("dnsNames = %v, missing %s", cert.Spec.DNSNames, name)
		}
	}
	assertALSCertMounted(t, m, "auspex-als-tls")
}

func TestALSTLSCertManagerDNSNamesFollowTheServiceName(t *testing.T) {
	m := renderRelease(t, "edge", requiredValues, `
als:
  tls:
    mode: certManager
    certManager:
      issuerRef:
        name: internal-ca
`)
	var cert certificate
	m.get(t, "Certificate/edge-auspex-als-tls", &cert)

	if !slices.Contains(cert.Spec.DNSNames, "auspex.observability.svc") {
		t.Errorf("dnsNames = %v, want the Service name auspex", cert.Spec.DNSNames)
	}
}

func TestALSTLSCertManagerDNSNamesAreConfigurable(t *testing.T) {
	m := render(t, requiredValues, `
als:
  tls:
    mode: certManager
    certManager:
      issuerRef:
        name: internal-ca
      dnsNames: [als.example.com]
`)
	var cert certificate
	m.get(t, "Certificate/auspex-als-tls", &cert)

	if !slices.Equal(cert.Spec.DNSNames, []string{"als.example.com"}) {
		t.Errorf("dnsNames = %v, want [als.example.com]", cert.Spec.DNSNames)
	}
}

func TestALSTLSCertManagerRequiresIssuer(t *testing.T) {
	out := renderError(t, requiredValues, `
als:
  tls:
    mode: certManager
`)
	if !strings.Contains(out, "als.tls.certManager.issuerRef.name") {
		t.Errorf("error does not name als.tls.certManager.issuerRef.name:\n%s", out)
	}
}

type certificate struct {
	APIVersion string `json:"apiVersion"`
	Metadata   struct {
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Spec struct {
		SecretName  string   `json:"secretName"`
		DNSNames    []string `json:"dnsNames"`
		Duration    string   `json:"duration"`
		RenewBefore string   `json:"renewBefore"`
		IssuerRef   struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"issuerRef"`
	} `json:"spec"`
}

// assertALSCertMounted checks that the injected cert and key paths resolve to
// the whole Secret, so kubelet's atomic swap reaches the hot reload.
func assertALSCertMounted(t *testing.T, m manifests, secret string) {
	t.Helper()
	tls := renderedConfig(t, m).ALS.TLS
	if tls.CertFile == "" || tls.KeyFile == "" {
		t.Fatalf("als.tls = %+v, want cert and key paths injected", tls)
	}
	pod := deployment(t, m).Spec.Template.Spec
	for _, path := range []string{tls.CertFile, tls.KeyFile} {
		assertMounted(t, pod, path, secretVolume(secret))
	}
	for _, mount := range pod.Containers[0].VolumeMounts {
		if strings.HasPrefix(tls.CertFile, mount.MountPath) && mount.SubPath != "" {
			t.Errorf("cert mounted with subPath %q; hot reload never sees updates", mount.SubPath)
		}
	}
	src := volumeFor(t, pod, tls.CertFile).Secret
	if len(src.Items) != 0 {
		t.Errorf("cert Secret volume projects items %v, want the whole Secret", src.Items)
	}
	if !strings.HasSuffix(tls.CertFile, "/tls.crt") || !strings.HasSuffix(tls.KeyFile, "/tls.key") {
		t.Errorf("als.tls = %+v, want the tls.crt and tls.key keys", tls)
	}
}
