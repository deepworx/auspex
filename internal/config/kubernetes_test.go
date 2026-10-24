package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/deepworx/auspex/internal/config"
)

func TestTombstoneRetentionDefaultsToTenMinutes(t *testing.T) {
	cfg, err := config.Parse([]byte("cluster: c\nclickhouse:\n  url: https://ch:8443\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Kubernetes.TombstoneRetention; got != 10*time.Minute {
		t.Errorf("tombstone_retention = %s, want 10m", got)
	}
}

func TestTombstoneRetentionParsesDuration(t *testing.T) {
	cfg, err := config.Parse([]byte("cluster: c\nclickhouse:\n  url: https://ch:8443\nkubernetes:\n  tombstone_retention: 90s\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Kubernetes.TombstoneRetention; got != 90*time.Second {
		t.Errorf("tombstone_retention = %s, want 1m30s", got)
	}
}

func TestTombstoneRetentionMustBePositive(t *testing.T) {
	_, err := config.Parse([]byte("cluster: c\nclickhouse:\n  url: https://ch:8443\nkubernetes:\n  tombstone_retention: 0s\n"))
	if err == nil || !strings.Contains(err.Error(), "kubernetes.tombstone_retention") {
		t.Errorf("err = %v, want a kubernetes.tombstone_retention error", err)
	}
}
