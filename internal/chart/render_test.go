// Package chart tests the Helm chart under charts/auspex at the
// `helm template` seam: it renders the chart with given values and asserts on
// the resulting manifests. The geoipupdate sidecar's command also runs on its
// image, see geoip_updater_test.go.
package chart

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const chartDir = "../../charts/auspex"

// requiredValues are the minimum values a release needs to render.
const requiredValues = `
config:
  cluster: test-cluster
  clickhouse:
    url: https://clickhouse.example.com:8443
clickhouse:
  existingSecret: auspex-clickhouse
`

// manifests is a rendered release, indexed by kind and name.
type manifests map[string][]byte

func render(t *testing.T, values ...string) manifests {
	t.Helper()
	return renderRelease(t, "auspex", values...)
}

func renderRelease(t *testing.T, release string, values ...string) manifests {
	t.Helper()
	out, err := helmTemplate(t, release, values...)
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, out)
	}
	m := manifests{}
	for _, doc := range strings.Split(out, "\n---") {
		var meta struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		if err := yaml.Unmarshal([]byte(doc), &meta); err != nil {
			t.Fatalf("decode manifest: %v\n%s", err, doc)
		}
		if meta.Kind == "" {
			continue
		}
		m[meta.Kind+"/"+meta.Metadata.Name] = []byte(doc)
	}
	return m
}

func renderError(t *testing.T, values ...string) string {
	t.Helper()
	out, err := helmTemplate(t, "auspex", values...)
	if err == nil {
		t.Fatalf("helm template succeeded, want an error\n%s", out)
	}
	return out
}

func helmTemplate(t *testing.T, release string, values ...string) (string, error) {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm not installed")
	}
	args := []string{"template", release, chartDir, "--namespace", "observability"}
	for i, v := range values {
		path := filepath.Join(t.TempDir(), "values-"+string(rune('a'+i))+".yaml")
		if err := os.WriteFile(path, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--values", path)
	}
	var out bytes.Buffer
	cmd := exec.Command(helm, args...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	return out.String(), err
}

// get decodes the manifest kind/name into dest.
func (m manifests) get(t *testing.T, key string, dest any) {
	t.Helper()
	doc, ok := m[key]
	if !ok {
		t.Fatalf("no %s rendered; have %v", key, m.keys())
	}
	if err := yaml.Unmarshal(doc, dest); err != nil {
		t.Fatalf("decode %s: %v", key, err)
	}
}

func (m manifests) has(key string) bool {
	_, ok := m[key]
	return ok
}

func (m manifests) keys() []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func assertEqual[T comparable](t *testing.T, field string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}
