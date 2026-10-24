// Package image tests the container image built from the repository's
// Dockerfile. Building takes a while, so the test only runs with
// AUSPEX_IMAGE_TEST=1.
package image

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const config = `
cluster: image-test
clickhouse:
  url: https://clickhouse.invalid:8443
  username_file: /etc/auspex/clickhouse/username
  password_file: /etc/auspex/clickhouse/password
`

// kubeconfig points at an unreachable API server: the binary needs a
// Kubernetes config to start, and liveness doesn't wait for informers.
const kubeconfig = `
apiVersion: v1
kind: Config
clusters:
  - name: none
    cluster:
      server: https://127.0.0.1:1
contexts:
  - name: none
    context:
      cluster: none
      user: none
users:
  - name: none
    user: {}
current-context: none
`

func TestImageServesAsNonRootOnReadOnlyRootFilesystem(t *testing.T) {
	if os.Getenv("AUSPEX_IMAGE_TEST") != "1" {
		t.Skip("set AUSPEX_IMAGE_TEST=1 to build and run the image")
	}
	tag := fmt.Sprintf("auspex:image-test-%d", time.Now().UnixNano())
	docker(t, "build", "--tag", tag, "../..")
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", tag).Run() })

	user := docker(t, "image", "inspect", "--format", "{{.Config.User}}", tag)
	uid, _, _ := strings.Cut(user, ":")
	if n, err := strconv.Atoi(uid); err != nil || n == 0 {
		t.Errorf("image user = %q, want a numeric non-root UID", user)
	}

	dir := t.TempDir()
	write(t, filepath.Join(dir, "config.yaml"), config)
	write(t, filepath.Join(dir, "clickhouse", "username"), "auspex")
	write(t, filepath.Join(dir, "clickhouse", "password"), "secret")
	write(t, filepath.Join(dir, "kubeconfig"), kubeconfig)
	container := docker(t, "run", "--detach",
		"--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--volume", dir+":/etc/auspex:ro",
		"--env", "KUBECONFIG=/etc/auspex/kubeconfig",
		"--publish", "127.0.0.1::8081",
		tag)
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", container).CombinedOutput()
			t.Logf("container logs:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "--force", container).Run()
	})
	addr := docker(t, "port", container, "8081/tcp")

	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := http.Get("http://" + strings.Split(addr, "\n")[0] + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("GET /healthz never returned 200: %v %v", resp, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("docker", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
