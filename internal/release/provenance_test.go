// Package release tests the release workflow's signing setup: the SLSA
// provenance predicate it attests and the identity consumers verify against.
package release

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

const provenanceScript = "../../.github/scripts/slsa-provenance.sh"

type provenance struct {
	BuildDefinition struct {
		BuildType          string `json:"buildType"`
		ExternalParameters struct {
			Workflow struct {
				Ref        string `json:"ref"`
				Repository string `json:"repository"`
				Path       string `json:"path"`
			} `json:"workflow"`
		} `json:"externalParameters"`
		InternalParameters struct {
			GitHub struct {
				EventName         string `json:"event_name"`
				RepositoryID      string `json:"repository_id"`
				RepositoryOwnerID string `json:"repository_owner_id"`
				RunnerEnvironment string `json:"runner_environment"`
			} `json:"github"`
		} `json:"internalParameters"`
		ResolvedDependencies []struct {
			URI    string            `json:"uri"`
			Digest map[string]string `json:"digest"`
		} `json:"resolvedDependencies"`
	} `json:"buildDefinition"`
	RunDetails struct {
		Builder struct {
			ID string `json:"id"`
		} `json:"builder"`
		Metadata struct {
			InvocationID string `json:"invocationId"`
		} `json:"metadata"`
	} `json:"runDetails"`
}

func TestProvenanceDescribesTheReleaseRun(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed")
	}

	cmd := exec.Command("bash", provenanceScript)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GITHUB_SERVER_URL=https://github.com",
		"GITHUB_REPOSITORY=deepworx/auspex",
		"GITHUB_REPOSITORY_ID=1001",
		"GITHUB_REPOSITORY_OWNER_ID=2002",
		"GITHUB_WORKFLOW_REF=deepworx/auspex/.github/workflows/release-please.yml@refs/heads/main",
		"GITHUB_EVENT_NAME=push",
		"GITHUB_RUN_ID=42",
		"GITHUB_RUN_ATTEMPT=3",
		"RUNNER_ENVIRONMENT=github-hosted",
		"SOURCE_REF=refs/tags/v0.2.0",
		"SOURCE_COMMIT=0123456789abcdef0123456789abcdef01234567",
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v", provenanceScript, err)
	}

	var got provenance
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("predicate is not JSON: %v\n%s", err, out)
	}

	def := got.BuildDefinition
	checks := []struct{ name, got, want string }{
		{"buildType", def.BuildType, "https://actions.github.io/buildtypes/workflow/v1"},
		{"workflow.ref", def.ExternalParameters.Workflow.Ref, "refs/heads/main"},
		{"workflow.repository", def.ExternalParameters.Workflow.Repository, "https://github.com/deepworx/auspex"},
		{"workflow.path", def.ExternalParameters.Workflow.Path, ".github/workflows/release-please.yml"},
		{"github.event_name", def.InternalParameters.GitHub.EventName, "push"},
		{"github.repository_id", def.InternalParameters.GitHub.RepositoryID, "1001"},
		{"github.repository_owner_id", def.InternalParameters.GitHub.RepositoryOwnerID, "2002"},
		{"github.runner_environment", def.InternalParameters.GitHub.RunnerEnvironment, "github-hosted"},
		{"builder.id", got.RunDetails.Builder.ID, signingIdentity},
		{"invocationId", got.RunDetails.Metadata.InvocationID, "https://github.com/deepworx/auspex/actions/runs/42/attempts/3"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}

	if len(def.ResolvedDependencies) != 1 {
		t.Fatalf("resolvedDependencies has %d entries, want 1", len(def.ResolvedDependencies))
	}
	source := def.ResolvedDependencies[0]
	if want := "git+https://github.com/deepworx/auspex@refs/tags/v0.2.0"; source.URI != want {
		t.Errorf("source uri = %q, want %q", source.URI, want)
	}
	if want := "0123456789abcdef0123456789abcdef01234567"; source.Digest["gitCommit"] != want {
		t.Errorf("source gitCommit = %q, want %q", source.Digest["gitCommit"], want)
	}
}

func TestProvenanceFailsWithoutTheSourceCommit(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed")
	}

	cmd := exec.Command("bash", provenanceScript)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if out, err := cmd.Output(); err == nil {
		t.Fatalf("script succeeded without inputs and printed:\n%s", out)
	}
}
