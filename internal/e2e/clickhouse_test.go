package e2e

import (
	"os"
	"path/filepath"
	"testing"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

func TestClickHouseUsernameIsReadFromFile(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, dir string) {
		path := filepath.Join(dir, "username")
		if err := os.WriteFile(path, []byte(harness.Username+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.ClickHouse.Username = "ignored-when-file-is-set"
		cfg.ClickHouse.UsernameFile = path
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gateway-pod-1"})

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.New(harness.Epoch)},
	})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
}
