package chart

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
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
	assertEqual(t, "image", image, "registry.example.org/team/auspex:0.1.0")
}

var internalNames = regexp.MustCompile(`(?i)deep\s*worx`)

func TestRenderedDefaultsContainNoInternalNames(t *testing.T) {
	m := render(t, requiredValues)
	for key, doc := range m {
		if loc := internalNames.FindIndex(doc); loc != nil {
			t.Errorf("%s contains %q", key, doc[loc[0]:loc[1]])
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
		if loc := internalNames.FindIndex(data); loc != nil {
			t.Errorf("%s contains %q", path, data[loc[0]:loc[1]])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
