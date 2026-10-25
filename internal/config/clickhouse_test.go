package config_test

import (
	"testing"

	"github.com/deepworx/auspex/internal/config"
)

func TestClickHouseTableDefaultsToAccessLogs(t *testing.T) {
	cfg, err := config.Parse([]byte("cluster: c\nclickhouse:\n  url: https://ch:8443\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ClickHouse.Table; got != "access_logs" {
		t.Errorf("clickhouse.table = %q, want access_logs", got)
	}
}

func TestClickHouseTableIsConfigurable(t *testing.T) {
	cfg, err := config.Parse([]byte("cluster: c\nclickhouse:\n  url: https://ch:8443\n  table: access_logs_test\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ClickHouse.Table; got != "access_logs_test" {
		t.Errorf("clickhouse.table = %q, want access_logs_test", got)
	}
}
