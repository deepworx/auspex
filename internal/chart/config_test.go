package chart

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/deepworx/auspex/internal/config"
)

func TestRenderingWithoutClusterFails(t *testing.T) {
	out := renderError(t, `
clickhouse:
  existingSecret: auspex-clickhouse
`)
	if !strings.Contains(out, "config.cluster") {
		t.Errorf("error does not name config.cluster:\n%s", out)
	}
}

func TestRenderingWithoutClickHouseSecretFails(t *testing.T) {
	out := renderError(t, `
config:
  cluster: test-cluster
`)
	if !strings.Contains(out, "clickhouse.existingSecret") {
		t.Errorf("error does not name clickhouse.existingSecret:\n%s", out)
	}
}

func TestConfigMapHoldsUserConfigWithMountedPaths(t *testing.T) {
	m := render(t, requiredValues, `
config:
  clickhouse:
    database: logs
    table: access_logs_test
`)
	cfg := renderedConfig(t, m)

	assertEqual(t, "cluster", cfg.Cluster, "test-cluster")
	assertEqual(t, "clickhouse.url", cfg.ClickHouse.URL, "https://clickhouse.example.com:8443")
	assertEqual(t, "clickhouse.database", cfg.ClickHouse.Database, "logs")
	assertEqual(t, "clickhouse.table", cfg.ClickHouse.Table, "access_logs_test")
	assertEqual(t, "clickhouse.username_file", cfg.ClickHouse.UsernameFile, "/etc/auspex/clickhouse/username")
	assertEqual(t, "clickhouse.password_file", cfg.ClickHouse.PasswordFile, "/etc/auspex/clickhouse/password")
	assertEqual(t, "clickhouse.ca_file", cfg.ClickHouse.CAFile, "")
	assertEqual(t, "als.listen_address", cfg.ALS.ListenAddress, ":8080")
	assertEqual(t, "admin.listen_address", cfg.Admin.ListenAddress, ":8081")
}

func TestConfigMapIsMountedAtTheConfigPath(t *testing.T) {
	m := render(t, requiredValues)
	pod := deployment(t, m).Spec.Template.Spec

	assertMounted(t, pod, "/etc/auspex/config.yaml", configMapVolume("auspex"))
	assertMounted(t, pod, "/etc/auspex/clickhouse/username", secretVolume("auspex-clickhouse"))
	assertMounted(t, pod, "/etc/auspex/clickhouse/password", secretVolume("auspex-clickhouse"))
	if args := strings.Join(pod.Containers[0].Args, " "); !strings.Contains(args, "--config=/etc/auspex/config.yaml") {
		t.Errorf("args = %q, want --config=/etc/auspex/config.yaml", args)
	}
}

func TestClickHouseSecretKeysAreConfigurable(t *testing.T) {
	m := render(t, requiredValues, `
clickhouse:
  usernameKey: user
  passwordKey: pass
`)
	pod := deployment(t, m).Spec.Template.Spec
	src := volumeFor(t, pod, "/etc/auspex/clickhouse/password").Secret
	keys := map[string]string{}
	for _, item := range src.Items {
		keys[item.Path] = item.Key
	}
	assertEqual(t, "username key", keys["username"], "user")
	assertEqual(t, "password key", keys["password"], "pass")
}

func TestClickHouseCAFromSecret(t *testing.T) {
	m := render(t, requiredValues, `
clickhouse:
  ca:
    existingSecret: warehouse-ca
    key: bundle.pem
`)
	assertEqual(t, "clickhouse.ca_file", renderedConfig(t, m).ClickHouse.CAFile, "/etc/auspex/clickhouse-ca/ca.crt")
	pod := deployment(t, m).Spec.Template.Spec
	src := volumeFor(t, pod, "/etc/auspex/clickhouse-ca/ca.crt")
	if src.Secret == nil || src.Secret.SecretName != "warehouse-ca" || src.Secret.Items[0].Key != "bundle.pem" {
		t.Errorf("CA volume = %+v, want key bundle.pem of Secret warehouse-ca", src)
	}
}

func TestClickHouseCAFromConfigMap(t *testing.T) {
	m := render(t, requiredValues, `
clickhouse:
  ca:
    existingConfigMap: warehouse-ca
`)
	assertEqual(t, "clickhouse.ca_file", renderedConfig(t, m).ClickHouse.CAFile, "/etc/auspex/clickhouse-ca/ca.crt")
	pod := deployment(t, m).Spec.Template.Spec
	src := volumeFor(t, pod, "/etc/auspex/clickhouse-ca/ca.crt")
	if src.ConfigMap == nil || src.ConfigMap.Name != "warehouse-ca" || src.ConfigMap.Items[0].Key != "ca.crt" {
		t.Errorf("CA volume = %+v, want key ca.crt of ConfigMap warehouse-ca", src)
	}
}

func TestClickHouseCAFromBothSourcesFails(t *testing.T) {
	renderError(t, requiredValues, `
clickhouse:
  ca:
    existingSecret: a
    existingConfigMap: b
`)
}

func TestConfigChangeChangesPodChecksum(t *testing.T) {
	before := deployment(t, render(t, requiredValues)).Spec.Template.Annotations["checksum/config"]
	after := deployment(t, render(t, requiredValues, `
config:
  clickhouse:
    database: other
`)).Spec.Template.Annotations["checksum/config"]

	if before == "" {
		t.Fatal("pod has no checksum/config annotation")
	}
	if before == after {
		t.Errorf("checksum/config unchanged after a config change: %s", before)
	}
}

// renderedConfig parses the ConfigMap the way the binary does, so the test
// also proves the rendered file is valid Auspex config.
func renderedConfig(t *testing.T, m manifests) config.Config {
	t.Helper()
	var cm corev1.ConfigMap
	m.get(t, "ConfigMap/auspex", &cm)
	cfg, err := config.Parse([]byte(cm.Data["config.yaml"]))
	if err != nil {
		t.Fatalf("rendered config is invalid: %v\n%s", err, cm.Data["config.yaml"])
	}
	return cfg
}

func deployment(t *testing.T, m manifests) appsv1.Deployment {
	t.Helper()
	var d appsv1.Deployment
	m.get(t, "Deployment/auspex", &d)
	return d
}

type volumeMatcher func(corev1.VolumeSource) bool

func configMapVolume(name string) volumeMatcher {
	return func(v corev1.VolumeSource) bool { return v.ConfigMap != nil && v.ConfigMap.Name == name }
}

func secretVolume(name string) volumeMatcher {
	return func(v corev1.VolumeSource) bool { return v.Secret != nil && v.Secret.SecretName == name }
}

func assertMounted(t *testing.T, pod corev1.PodSpec, path string, match volumeMatcher) {
	t.Helper()
	if src := volumeFor(t, pod, path); !match(src) {
		t.Errorf("%s comes from %+v", path, src)
	}
}

// volumeFor resolves which volume (and key) provides the file at path in the
// auspex container, following mount paths and items like the kubelet does.
func volumeFor(t *testing.T, pod corev1.PodSpec, path string) corev1.VolumeSource {
	t.Helper()
	volumes := map[string]corev1.VolumeSource{}
	for _, v := range pod.Volumes {
		volumes[v.Name] = v.VolumeSource
	}
	for _, mount := range pod.Containers[0].VolumeMounts {
		src := volumes[mount.Name]
		if mount.SubPath != "" {
			if mount.MountPath == path && provides(src, mount.SubPath) {
				return src
			}
			continue
		}
		rel, ok := strings.CutPrefix(path, strings.TrimSuffix(mount.MountPath, "/")+"/")
		if ok && provides(src, rel) {
			return src
		}
	}
	dump, _ := yaml.Marshal(pod)
	t.Fatalf("no volume provides %s\n%s", path, dump)
	return corev1.VolumeSource{}
}

func provides(src corev1.VolumeSource, rel string) bool {
	var items []corev1.KeyToPath
	switch {
	case src.Secret != nil:
		items = src.Secret.Items
	case src.ConfigMap != nil:
		items = src.ConfigMap.Items
	default:
		return true
	}
	if len(items) == 0 {
		return true
	}
	for _, item := range items {
		if item.Path == rel {
			return true
		}
	}
	return false
}
