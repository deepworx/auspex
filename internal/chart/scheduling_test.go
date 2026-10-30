package chart

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestSchedulingValuesPassThrough(t *testing.T) {
	d := deployment(t, render(t, requiredValues, `
nodeSelector:
  pool: ingest
tolerations:
  - key: dedicated
    operator: Equal
    value: ingest
    effect: NoSchedule
affinity:
  nodeAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
      nodeSelectorTerms:
        - matchExpressions:
            - key: pool
              operator: In
              values: [ingest]
topologySpreadConstraints:
  - maxSkew: 1
    topologyKey: topology.kubernetes.io/zone
    whenUnsatisfiable: ScheduleAnyway
    labelSelector:
      matchLabels:
        app.kubernetes.io/name: auspex
priorityClassName: platform-critical
imagePullSecrets:
  - name: registry-credentials
podAnnotations:
  example.com/team: platform
podLabels:
  example.com/tier: ingest
`))
	pod := d.Spec.Template.Spec

	assertEqual(t, "nodeSelector", pod.NodeSelector["pool"], "ingest")
	if len(pod.Tolerations) != 1 || pod.Tolerations[0].Key != "dedicated" {
		t.Errorf("tolerations = %+v", pod.Tolerations)
	}
	if pod.Affinity == nil || pod.Affinity.NodeAffinity == nil {
		t.Errorf("affinity = %+v", pod.Affinity)
	}
	if len(pod.TopologySpreadConstraints) != 1 || pod.TopologySpreadConstraints[0].TopologyKey != "topology.kubernetes.io/zone" {
		t.Errorf("topologySpreadConstraints = %+v", pod.TopologySpreadConstraints)
	}
	assertEqual(t, "priorityClassName", pod.PriorityClassName, "platform-critical")
	if len(pod.ImagePullSecrets) != 1 || pod.ImagePullSecrets[0].Name != "registry-credentials" {
		t.Errorf("imagePullSecrets = %+v", pod.ImagePullSecrets)
	}
	assertEqual(t, "pod annotation", d.Spec.Template.Annotations["example.com/team"], "platform")
	assertEqual(t, "pod label", d.Spec.Template.Labels["example.com/tier"], "ingest")
}

func TestImageDefaultsToTheChartAppVersion(t *testing.T) {
	m := render(t, requiredValues, `
image:
  repository: registry.example.org/team/auspex
`)
	image := deployment(t, m).Spec.Template.Spec.Containers[0].Image
	assertEqual(t, "image", image, "registry.example.org/team/auspex:"+chartAppVersion(t))
}

func TestImageDefaultsToThePublishedImage(t *testing.T) {
	image := deployment(t, render(t, requiredValues)).Spec.Template.Spec.Containers[0].Image
	assertEqual(t, "image", image, "ghcr.io/deepworx/auspex:"+chartAppVersion(t))
}

func TestImageWithDigestKeepsTheTag(t *testing.T) {
	const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	for name, tc := range map[string]struct {
		tag  string
		want string
	}{
		"chart appVersion": {tag: "", want: "ghcr.io/deepworx/auspex:" + chartAppVersion(t) + "@" + digest},
		"explicit tag":     {tag: "1.2.3", want: "ghcr.io/deepworx/auspex:1.2.3@" + digest},
	} {
		t.Run(name, func(t *testing.T) {
			d := deployment(t, render(t, requiredValues, `
image:
  tag: "`+tc.tag+`"
  digest: `+digest+"\n"))
			assertEqual(t, "image", d.Spec.Template.Spec.Containers[0].Image, tc.want)
		})
	}
}

func TestDigestStaysOutOfTheVersionLabel(t *testing.T) {
	d := deployment(t, render(t, requiredValues, `
image:
  digest: sha256:1111111111111111111111111111111111111111111111111111111111111111
`))
	assertEqual(t, "version label", d.Labels["app.kubernetes.io/version"], chartAppVersion(t))
}

// chartAppVersion reads appVersion from Chart.yaml, which release-please bumps
// on every release.
func chartAppVersion(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var chart struct {
		AppVersion string `json:"appVersion"`
	}
	if err := yaml.Unmarshal(data, &chart); err != nil {
		t.Fatal(err)
	}
	if chart.AppVersion == "" {
		t.Fatal("Chart.yaml has no appVersion")
	}
	return chart.AppVersion
}

var (
	internalNames = regexp.MustCompile(`(?i)deep\s*worx`)
	// publishedRefs are the published image and chart references, the only
	// internal names the chart may carry.
	publishedRefs = regexp.MustCompile(`ghcr\.io/deepworx/(?:charts/)?auspex([^A-Za-z0-9_./-]|$)`)
)

// internalName returns the first internal name in data outside the
// published references, or "" if there is none.
func internalName(data []byte) string {
	rest := publishedRefs.ReplaceAll(data, []byte("$1"))
	return string(internalNames.Find(rest))
}

func TestInternalNameCheckExemptsOnlyThePublishedImage(t *testing.T) {
	for _, tc := range []struct {
		text string
		want string
	}{
		{"repository: ghcr.io/deepworx/auspex\n", ""},
		{`image: "ghcr.io/deepworx/auspex:1.2.3"`, ""},
		{"repository: ghcr.io/deepworx/auspex-debug", "deepworx"},
		{"oci://ghcr.io/deepworx/charts/auspex --version 1.2.3", ""},
		{"oci://ghcr.io/deepworx/charts/other", "deepworx"},
		{"oci://ghcr.io/deepworx/charts/auspex-debug", "deepworx"},
		{"repository: ghcr.io/DeepWorx/auspex", "DeepWorx"},
		{"ghcr.io/deepworx/auspex and Deep Worx GmbH", "Deep Worx"},
	} {
		assertEqual(t, tc.text, internalName([]byte(tc.text)), tc.want)
	}
}

func TestRenderedDefaultsContainNoInternalNames(t *testing.T) {
	m := render(t, requiredValues)
	for key, doc := range m {
		if name := internalName(doc); name != "" {
			t.Errorf("%s contains %q", key, name)
		}
	}
}

func TestChartSourcesContainNoInternalNames(t *testing.T) {
	err := filepath.WalkDir(chartDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if name := internalName(data); name != "" {
			t.Errorf("%s contains %q", path, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
