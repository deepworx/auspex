// Package e2e exercises Auspex at its primary seam: the service assembled
// in-process, fed by a real ALS client and writing into a real ClickHouse.
package e2e

import (
	"testing"

	"github.com/deepworx/auspex/internal/harness"
)

func TestMain(m *testing.M) {
	harness.Main(m)
}
