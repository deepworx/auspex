package chart

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests in this file run the rendered geoipupdate sidecar on its real
// image, so its command meets the image's shell. Stubs on the PATH stand in
// for geoipupdate, which would call MaxMind, and for sleep, whose waits last
// days.

const failingGeoipupdate = `#!/bin/sh
echo "run $*"
echo "429 LIMIT_EXCEEDED" >&2
exit 1
`

const succeedingGeoipupdate = `#!/bin/sh
echo "run $*"
`

const recordedWaitCount = 20

// recordingSleep logs each wait and returns at once, then blocks for real
// after recordedWaitCount so the logs stay short.
var recordingSleep = fmt.Sprintf(`#!/bin/sh
echo "wait $1"
count=$(cat /tmp/waits 2>/dev/null)
count=$((count + 1))
echo "$count" >/tmp/waits
[ "$count" -lt %d ] || exec /bin/sleep 3600
`, recordedWaitCount)

var waitLine = regexp.MustCompile(`(?m)^wait (\d+)$`)

func TestGeoIPUpdaterOutlivesFailedRuns(t *testing.T) {
	id := startUpdater(t, map[string]string{"geoipupdate": failingGeoipupdate, "sleep": recordingSleep})

	logs := awaitLogs(t, id, func(logs string) bool { return len(waitsIn(t, logs)) == recordedWaitCount })

	assertEqual(t, "container running", dockerOutput(t, "inspect", "--format", "{{.State.Running}}", id), "true")
	for _, want := range []string{"run --output", "429 LIMIT_EXCEEDED", "failed"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
}

func TestGeoIPUpdaterWaitFollowsTheLastRunWithJitter(t *testing.T) {
	for name, tc := range map[string]struct {
		run      string
		min, max int
	}{
		"after a success": {succeedingGeoipupdate, 259200, 285120},
		"after a failure": {failingGeoipupdate, 3600, 3960},
	} {
		t.Run(name, func(t *testing.T) {
			id := startUpdater(t, map[string]string{"geoipupdate": tc.run, "sleep": recordingSleep})

			logs := awaitLogs(t, id, func(logs string) bool { return len(waitsIn(t, logs)) == recordedWaitCount })

			waits := waitsIn(t, logs)
			distinct := map[int]bool{}
			for _, wait := range waits {
				distinct[wait] = true
				if wait < tc.min || wait > tc.max {
					t.Errorf("wait = %d, want within [%d, %d]", wait, tc.min, tc.max)
				}
			}
			if len(distinct) == 1 {
				t.Errorf("waits %v carry no jitter", waits)
			}
		})
	}
}

func TestGeoIPUpdaterFirstRunStartsImmediately(t *testing.T) {
	id := startUpdater(t, map[string]string{"geoipupdate": succeedingGeoipupdate})

	awaitLogs(t, id, func(logs string) bool { return strings.Contains(logs, "run --output") })
}

func TestGeoIPUpdaterStopsOnSIGTERM(t *testing.T) {
	for name, tc := range map[string]struct{ run, reached string }{
		"during a wait": {succeedingGeoipupdate, "next run in"},
		"during a run":  {"#!/bin/sh\necho started\nexec /bin/sleep 3600\n", "started"},
	} {
		t.Run(name, func(t *testing.T) {
			id := startUpdater(t, map[string]string{"geoipupdate": tc.run})
			awaitLogs(t, id, func(logs string) bool { return strings.Contains(logs, tc.reached) })

			start := time.Now()
			dockerOutput(t, "stop", "--time", "20", id)

			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("stopping took %s, want seconds", took)
			}
			assertEqual(t, "exit code", dockerOutput(t, "inspect", "--format", "{{.State.ExitCode}}", id), "0")
		})
	}
}

// startUpdater runs the sidecar with the pod's security settings and returns
// the container ID. stubs maps binary names to scripts replacing them.
func startUpdater(t *testing.T, stubs map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed")
	}
	updater := container(deployment(t, render(t, requiredValues, geoipUpdaterValues)).Spec.Template.Spec, "geoipupdate")
	if updater == nil {
		t.Fatal("no geoipupdate container")
	}
	if len(updater.Command) == 0 {
		t.Fatal("geoipupdate keeps the image entrypoint, which exits on a failed run")
	}

	stubDir := t.TempDir()
	for name, script := range stubs {
		if err := os.WriteFile(filepath.Join(stubDir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{
		"run", "--detach",
		"--user", "65532:65532",
		"--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--tmpfs", "/tmp",
		"--volume", stubDir + ":/usr/local/bin:ro",
		"--entrypoint", updater.Command[0],
	}
	for _, e := range updater.Env {
		args = append(args, "--env", e.Name+"="+e.Value)
	}
	args = append(args, updater.Image)
	args = append(args, updater.Command[1:]...)

	id := dockerOutput(t, args...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("container logs:\n%s", containerLogs(t, id))
		}
		_ = exec.Command("docker", "rm", "--force", id).Run()
	})
	return id
}

func awaitLogs(t *testing.T, id string, done func(logs string) bool) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		logs := containerLogs(t, id)
		if done(logs) {
			return logs
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting on the container logs:\n%s", logs)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func waitsIn(t *testing.T, logs string) []int {
	t.Helper()
	var waits []int
	for _, match := range waitLine.FindAllStringSubmatch(logs, -1) {
		seconds, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatal(err)
		}
		waits = append(waits, seconds)
	}
	return waits
}

func containerLogs(t *testing.T, id string) string {
	t.Helper()
	out, err := exec.Command("docker", "logs", id).CombinedOutput()
	if err != nil {
		t.Fatalf("docker logs: %v\n%s", err, out)
	}
	return string(out)
}

func dockerOutput(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("docker", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}
