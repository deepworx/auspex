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

func TestValidateAcceptsPipelineSettings(t *testing.T) {
	t.Parallel()
	code, stderr := validate(t, `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
pipeline:
  queue_size: 1000
  inserters: 4
  flush_rows: 10000
  flush_bytes: 4194304
  flush_interval: 500ms
  drain_budget: 15s
als:
  max_stream_age: 10m
`)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr)
	}
}

func TestValidateAcceptsGeoIPFromS3(t *testing.T) {
	t.Parallel()
	code, stderr := validate(t, `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
geoip:
  s3:
    endpoint: https://s3.example
    region: eu-central-2
    bucket: geoip
    city_key: GeoLite2-City.mmdb
    asn_key: GeoLite2-ASN.mmdb
    access_key_id_file: /s3/access-key-id
    secret_access_key_file: /s3/secret-access-key
    poll_interval: 30m
    request_timeout: 1m
`)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr)
	}
}

func TestValidateRejectsInvalidGeoIPS3(t *testing.T) {
	t.Parallel()
	const complete = `
    endpoint: https://s3.example
    region: eu-central-2
    bucket: geoip
    city_key: GeoLite2-City.mmdb
    asn_key: GeoLite2-ASN.mmdb
    access_key_id_file: /s3/access-key-id
    secret_access_key_file: /s3/secret-access-key
`
	without := func(field string) string {
		var kept []string
		for line := range strings.Lines(complete) {
			if !strings.HasPrefix(strings.TrimSpace(line), field+":") {
				kept = append(kept, line)
			}
		}
		return strings.Join(kept, "")
	}
	tests := []struct {
		name    string
		geoip   string
		wantErr string
	}{
		{"with a City path", "  city_database: /geoip/city.mmdb\n  s3:" + complete, "geoip.s3 must not be combined with"},
		{"with an ASN path", "  asn_database: /geoip/asn.mmdb\n  s3:" + complete, "geoip.s3 must not be combined with"},
		{"no endpoint", "  s3:" + without("endpoint"), "geoip.s3.endpoint is required"},
		{"endpoint without scheme", "  s3:" + without("endpoint") + "    endpoint: s3.example\n", "geoip.s3.endpoint must be an http or https URL"},
		{"no region", "  s3:" + without("region"), "geoip.s3.region is required"},
		{"no bucket", "  s3:" + without("bucket"), "geoip.s3.bucket is required"},
		{"no access key", "  s3:" + without("access_key_id_file"), "geoip.s3.access_key_id_file is required"},
		{"no secret key", "  s3:" + without("secret_access_key_file"), "geoip.s3.secret_access_key_file is required"},
		{"no object key", "  s3:" + strings.ReplaceAll(without("city_key"), "    asn_key: GeoLite2-ASN.mmdb\n", ""), "geoip.s3 needs city_key or asn_key"},
		{"only a poll interval", "  s3:\n    poll_interval: 2h\n", "geoip.s3.endpoint is required"},
		{"only zero durations", "  s3:\n    poll_interval: 0s\n    request_timeout: 0s\n", "geoip.s3.endpoint is required"},
		{"non-positive poll interval", "  s3:" + complete + "    poll_interval: 0s\n", "geoip.s3.poll_interval must be positive"},
		{"non-positive request timeout", "  s3:" + complete + "    request_timeout: 0s\n", "geoip.s3.request_timeout must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			code, stderr := validate(t, `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
geoip:
`+tt.geoip)
			if code == 0 {
				t.Fatal("exit code = 0, want non-zero")
			}
			if !strings.Contains(stderr, tt.wantErr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, tt.wantErr)
			}
		})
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
			name: "empty ClickHouse table",
			config: `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
  table: ""
`,
			wantErr: "clickhouse.table must not be empty",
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
		{
			name: "no inserters",
			config: `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
pipeline:
  inserters: 0
`,
			wantErr: "pipeline.inserters must be at least 1",
		},
		{
			name: "non-positive max stream age",
			config: `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
als:
  max_stream_age: 0s
`,
			wantErr: "als.max_stream_age must be positive",
		},
		{
			name: "non-positive drain budget",
			config: `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
pipeline:
  drain_budget: 0s
`,
			wantErr: "pipeline.drain_budget must be positive",
		},
		{
			name: "unparsable flush interval",
			config: `
cluster: test
clickhouse:
  url: https://clickhouse.example:8443
pipeline:
  flush_interval: soon
`,
			wantErr: "cannot construct !!str `soon` into time.Duration",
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
