package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func validate(t *testing.T, content string) (int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"--config", writeConfig(t, content), "--validate"}, &stdout, &stderr)
	return code, stderr.String()
}

func TestValidateAcceptsValidConfig(t *testing.T) {
	t.Parallel()
	code, stderr := validate(t, `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
`)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr)
	}
}

func TestValidateRejectsInvalidConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		config  string
		wantErr string
	}{
		{
			name: "missing cluster",
			config: `
clickhouse:
  url: https://clickhouse.example:8443
`,
			wantErr: "cluster is required",
		},
		{
			name: "plain HTTP ClickHouse URL",
			config: `
cluster: test
clickhouse:
  url: http://clickhouse.example:8123
`,
			wantErr: "clickhouse.url must use https",
		},
		{
			name: "missing ClickHouse URL",
			config: `
cluster: test
`,
			wantErr: "clickhouse.url is required",
		},
		{
			name: "unknown key",
			config: `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
  passwort: secret
`,
			wantErr: "passwort",
		},
		{
			name: "ALS TLS cert without key",
			config: `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
als:
  tls:
    cert_file: /tls/tls.crt
`,
			wantErr: "als.tls.cert_file and als.tls.key_file must be set together",
		},
		{
			name: "invalid pod CIDR",
			config: `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
kubernetes:
  pod_cidrs: [10.244.0.0/16, 10.244.0.0]
`,
			wantErr: `kubernetes.pod_cidrs: invalid CIDR "10.244.0.0"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stderr := validate(t, tt.config)
			if code == 0 {
				t.Fatal("exit code = 0, want non-zero")
			}
			if !strings.Contains(stderr, tt.wantErr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, tt.wantErr)
			}
		})
	}
}
