// Package examples tests the Envoy Gateway example manifests under
// charts/auspex/examples: they must pass the Envoy Gateway CRD schemas and
// configure the sinks the spec asks for.
package examples

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const (
	examplesDir    = "../../charts/auspex/examples"
	envoyProxyFile = examplesDir + "/envoyproxy.yaml"
	ja3PolicyFile  = examplesDir + "/clienttrafficpolicy-ja3.yaml"
	crdDir         = "testdata/crds"
	schemaLocation = "{{.ResourceKind}}_{{.ResourceAPIVersion}}.json"
)

func TestExamplesPassEnvoyGatewaySchemas(t *testing.T) {
	for _, file := range []string{envoyProxyFile, ja3PolicyFile} {
		t.Run(filepath.Base(file), func(t *testing.T) {
			if out, err := kubeconform(t, file); err != nil {
				t.Errorf("kubeconform: %v\n%s", err, out)
			}
		})
	}
}

func TestSchemaValidationRejectsUnknownFields(t *testing.T) {
	var obj map[string]any
	decode(t, envoyProxyFile, &obj)
	obj["spec"].(map[string]any)["telemetry"].(map[string]any)["accessLogs"] = map[string]any{}
	invalid, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "invalid.yaml")
	if err := os.WriteFile(path, invalid, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := kubeconform(t, path)
	if err == nil || !strings.Contains(out, "accessLogs") {
		t.Errorf("kubeconform did not reject the unknown field accessLogs: %v\n%s", err, out)
	}
}

type alsSink struct {
	BackendRefs []struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		Port      int    `json:"port"`
	} `json:"backendRefs"`
	BackendSettings json.RawMessage `json:"backendSettings"`
	LogName         string          `json:"logName"`
	Type            string          `json:"type"`
	HTTP            struct {
		RequestHeaders  []string `json:"requestHeaders"`
		ResponseHeaders []string `json:"responseHeaders"`
	} `json:"http"`
}

type envoyProxy struct {
	Kind string `json:"kind"`
	Spec struct {
		Telemetry struct {
			AccessLog struct {
				Settings []struct {
					Type    string   `json:"type"`
					Matches []string `json:"matches"`
					Sinks   []struct {
						Type string  `json:"type"`
						ALS  alsSink `json:"als"`
					} `json:"sinks"`
				} `json:"settings"`
			} `json:"accessLog"`
		} `json:"telemetry"`
	} `json:"spec"`
}

func TestEnvoyProxyContainsOnlyAccessLogTelemetry(t *testing.T) {
	var obj map[string]any
	decode(t, envoyProxyFile, &obj)
	spec := obj["spec"].(map[string]any)
	if keys := mapKeys(spec); !slices.Equal(keys, []string{"telemetry"}) {
		t.Errorf("spec keys = %v, want [telemetry]", keys)
	}
	telemetry := spec["telemetry"].(map[string]any)
	if keys := mapKeys(telemetry); !slices.Equal(keys, []string{"accessLog"}) {
		t.Errorf("spec.telemetry keys = %v, want [accessLog]", keys)
	}
}

func TestEnvoyProxyHasHTTPAndTCPSinksToAuspex(t *testing.T) {
	sinks := sinksByType(t)

	for _, sinkType := range []string{"HTTP", "TCP"} {
		s, ok := sinks[sinkType]
		if !ok {
			t.Errorf("no %s ALS sink", sinkType)
			continue
		}
		if s.settingType != "" {
			t.Errorf("%s sink: setting type = %q, want unset", sinkType, s.settingType)
		}
		if s.als.LogName != "" {
			t.Errorf("%s sink: logName = %q, want unset", sinkType, s.als.LogName)
		}
		if s.als.BackendSettings != nil {
			t.Errorf("%s sink: backendSettings set, want plaintext gRPC", sinkType)
		}
		refs := s.als.BackendRefs
		if len(refs) != 1 || refs[0].Name != "auspex" || refs[0].Port != 8080 || refs[0].Namespace == "" {
			t.Errorf("%s sink: backendRefs = %+v, want one ref to auspex.<namespace>:8080", sinkType, refs)
		}
	}
	if len(sinks) != 2 {
		t.Errorf("got %d ALS sinks, want 2", len(sinks))
	}
}

func TestEnvoyProxySinksAreScopedByRouteKind(t *testing.T) {
	sinks := sinksByType(t)
	want := map[string][]string{
		"HTTP": {`xds.route_name.startsWith('httproute/') || xds.route_name.startsWith('grpcroute/')`},
		"TCP":  {`xds.filter_chain_name.startsWith('tlsroute/') || xds.filter_chain_name.startsWith('tcproute/')`},
	}
	for sinkType, matches := range want {
		if got := sinks[sinkType].matches; !slices.Equal(got, matches) {
			t.Errorf("%s sink matches = %q, want %q", sinkType, got, matches)
		}
	}
}

func TestEnvoyProxyHTTPSinkLogsSpecHeaders(t *testing.T) {
	sinks := sinksByType(t)
	http := sinks["HTTP"].als.HTTP
	if want := []string{"traceparent", "origin", "content-type"}; !slices.Equal(http.RequestHeaders, want) {
		t.Errorf("requestHeaders = %q, want %q", http.RequestHeaders, want)
	}
	if want := []string{"content-type", "location"}; !slices.Equal(http.ResponseHeaders, want) {
		t.Errorf("responseHeaders = %q, want %q", http.ResponseHeaders, want)
	}
	tcp := sinks["TCP"].als.HTTP
	if len(tcp.RequestHeaders)+len(tcp.ResponseHeaders) != 0 {
		t.Errorf("TCP sink logs headers: %+v", tcp)
	}
}

func TestJA3PolicyEnablesJA3Fingerprints(t *testing.T) {
	var policy struct {
		Kind string `json:"kind"`
		Spec struct {
			TLS struct {
				Fingerprints []string `json:"fingerprints"`
			} `json:"tls"`
		} `json:"spec"`
	}
	decode(t, ja3PolicyFile, &policy)
	if policy.Kind != "ClientTrafficPolicy" {
		t.Errorf("kind = %q, want ClientTrafficPolicy", policy.Kind)
	}
	if !slices.Equal(policy.Spec.TLS.Fingerprints, []string{"JA3"}) {
		t.Errorf("tls.fingerprints = %q, want [JA3]", policy.Spec.TLS.Fingerprints)
	}
}

type sink struct {
	settingType string
	matches     []string
	als         alsSink
}

func sinksByType(t *testing.T) map[string]sink {
	t.Helper()
	var proxy envoyProxy
	decode(t, envoyProxyFile, &proxy)
	if proxy.Kind != "EnvoyProxy" {
		t.Fatalf("kind = %q, want EnvoyProxy", proxy.Kind)
	}
	sinks := map[string]sink{}
	for _, setting := range proxy.Spec.Telemetry.AccessLog.Settings {
		for _, s := range setting.Sinks {
			if s.Type != "ALS" {
				continue
			}
			if _, dup := sinks[s.ALS.Type]; dup {
				t.Errorf("more than one %s ALS sink", s.ALS.Type)
			}
			sinks[s.ALS.Type] = sink{settingType: setting.Type, matches: setting.Matches, als: s.ALS}
		}
	}
	return sinks
}

func decode(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// kubeconform validates file strictly against JSON schemas generated from the
// vendored Envoy Gateway CRDs.
func kubeconform(t *testing.T, file string) (string, error) {
	t.Helper()
	bin, err := exec.LookPath("kubeconform")
	if err != nil {
		t.Skip("kubeconform not installed")
	}
	schemas := writeSchemas(t)
	cmd := exec.Command(bin, "-strict", "-summary", "-output", "text",
		"-schema-location", filepath.Join(schemas, schemaLocation), file)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	return out.String(), err
}
