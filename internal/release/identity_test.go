package release

import (
	"os"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	workflowPath = "../../.github/workflows/release-please.yml"

	// The Fulcio certificate of a keyless GitHub Actions signature names the
	// workflow file and the ref the run was triggered on.
	signingIdentity = "https://github.com/deepworx/auspex/.github/workflows/release-please.yml@refs/heads/main"
	oidcIssuer      = "https://token.actions.githubusercontent.com"
)

type workflow struct {
	On struct {
		Push struct {
			Branches []string `yaml:"branches"`
		} `yaml:"push"`
	} `yaml:"on"`
	Env map[string]string `yaml:"env"`
}

func readWorkflow(t *testing.T) workflow {
	t.Helper()
	data, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var w workflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatalf("%s: %v", workflowPath, err)
	}
	return w
}

func TestWorkflowSignsAsTheMainBranch(t *testing.T) {
	w := readWorkflow(t)

	if !slices.Equal(w.On.Push.Branches, []string{"main"}) {
		t.Errorf("release workflow runs on pushes to %v, want only main: the signing identity names refs/heads/main", w.On.Push.Branches)
	}
	if got := w.Env["SIGNING_IDENTITY"]; got != signingIdentity {
		t.Errorf("SIGNING_IDENTITY = %q, want %q", got, signingIdentity)
	}
	if got := w.Env["SIGNING_ISSUER"]; got != oidcIssuer {
		t.Errorf("SIGNING_ISSUER = %q, want %q", got, oidcIssuer)
	}
}

func TestDocsVerifyAgainstTheSigningIdentity(t *testing.T) {
	for _, doc := range []string{"../../README.md", "../../docs/releasing.md"} {
		data, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, want := range []string{signingIdentity, oidcIssuer} {
			if !strings.Contains(text, want) {
				t.Errorf("%s doesn't mention %s", doc, want)
			}
		}
	}
}
