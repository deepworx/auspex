package release

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	chartDir  = "../../charts/auspex"
	pinScript = "../../.github/scripts/pin-chart-image.sh"
	digest    = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
)

func TestPackagedChartPinsTheImage(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm not installed")
	}
	chart := copyChart(t)
	if out, err := pin(chart, digest); err != nil {
		t.Fatalf("pin: %v\n%s", err, out)
	}

	dest := t.TempDir()
	packaged := run(t, helm, "package", chart, "--destination", dest)
	tgz := strings.TrimSpace(packaged[strings.LastIndex(packaged, " ")+1:])
	rendered := run(t, helm, "template", "auspex", tgz,
		"--set", "config.cluster=test",
		"--set", "config.clickhouse.url=https://clickhouse.example.com:8443",
		"--set", "clickhouse.existingSecret=auspex-clickhouse")

	var version struct {
		AppVersion string `yaml:"appVersion"`
	}
	readYAML(t, filepath.Join(chart, "Chart.yaml"), &version)
	want := `image: "ghcr.io/deepworx/auspex:` + version.AppVersion + "@" + digest + `"`
	if !strings.Contains(rendered, want) {
		t.Errorf("packaged chart doesn't render %s:\n%s", want, imageLines(rendered))
	}
}

func TestPinRejectsAnythingButADigest(t *testing.T) {
	for _, bad := range []string{"", "1.2.3", "sha256:abc", "sha256:" + strings.Repeat("A", 64), digest + "\nimage: evil"} {
		chart := copyChart(t)
		before, _ := os.ReadFile(filepath.Join(chart, "values.yaml"))
		if out, err := pin(chart, bad); err == nil {
			t.Errorf("pin accepted %q\n%s", bad, out)
		}
		after, _ := os.ReadFile(filepath.Join(chart, "values.yaml"))
		if !bytes.Equal(before, after) {
			t.Errorf("pin changed values.yaml for %q", bad)
		}
	}
}

func TestPinFailsWithoutTheEmptyDigestValue(t *testing.T) {
	chart := copyChart(t)
	values := filepath.Join(chart, "values.yaml")
	if err := os.WriteFile(values, []byte("image:\n  repository: example.org/auspex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := pin(chart, digest); err == nil {
		t.Errorf("pin succeeded on values without image.digest\n%s", out)
	}
}

func TestPinWritesOnlyTheAuspexImage(t *testing.T) {
	chart := copyChart(t)
	values := filepath.Join(chart, "values.yaml")
	content := "other:\n  digest: \"\"\nimage:\n  digest: \"\"\n  pullPolicy: IfNotPresent\nlater:\n  digest: \"\"\n"
	if err := os.WriteFile(values, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := pin(chart, digest); err != nil {
		t.Fatalf("pin: %v\n%s", err, out)
	}
	got, err := os.ReadFile(values)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(content, "image:\n  digest: \"\"", "image:\n  digest: "+digest, 1)
	if string(got) != want {
		t.Errorf("values.yaml =\n%s\nwant\n%s", got, want)
	}
}

type workflowStep struct {
	Run string            `yaml:"run"`
	Env map[string]string `yaml:"env"`
}

func TestChartJobPinsTheReleasedImageBeforePackaging(t *testing.T) {
	data, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs struct {
			Chart struct {
				Steps []workflowStep `yaml:"steps"`
			} `yaml:"chart"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatalf("%s: %v", workflowPath, err)
	}
	stepRunning := func(command string) int {
		return slices.IndexFunc(w.Jobs.Chart.Steps, func(s workflowStep) bool {
			return strings.Contains(s.Run, command)
		})
	}

	pinStep, packageStep := stepRunning("pin-chart-image.sh"), stepRunning("helm package")
	if pinStep < 0 || packageStep < 0 || pinStep > packageStep {
		t.Fatalf("pin step at %d, package step at %d, want the pin first", pinStep, packageStep)
	}
	if got, want := w.Jobs.Chart.Steps[pinStep].Env["IMAGE_DIGEST"], "${{ needs.image.outputs.digest }}"; got != want {
		t.Errorf("pin step IMAGE_DIGEST = %q, want %q", got, want)
	}
}

func pin(chart, digest string) (string, error) {
	out, err := exec.Command("bash", pinScript, chart, digest).CombinedOutput()
	return string(out), err
}

func copyChart(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "auspex")
	if err := os.CopyFS(dir, os.DirFS(chartDir)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func run(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out)
}

func readYAML(t *testing.T, path string, dest any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, dest); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func imageLines(manifest string) string {
	return strings.Join(regexp.MustCompile(`(?m)^\s*image:.*$`).FindAllString(manifest, -1), "\n")
}
