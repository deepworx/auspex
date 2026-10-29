package e2e

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
	"github.com/deepworx/auspex/internal/row"
)

// Mapping and Enrichment rules are covered in-process by the enrichment
// package; this test checks that an Enriched Access Log with every column
// set survives the sink and the real ClickHouse schema.
func TestEnrichedAccessLogRoundTripsEveryColumn(t *testing.T) {
	t.Parallel()
	h := harness.New(t,
		withGeoIP(cityTestDB, asnTestDB),
		harness.WithConfig(func(cfg *config.Config, _ string) {
			cfg.DynamicMetadata.FilterNamespaces = []string{"envoy.filters.http.ext_authz"}
			cfg.Kubernetes.PodLabels = []string{"app"}
			cfg.Kubernetes.NamespaceLabels = []string{"tier"}
		}),
		harness.WithKubeObjects(
			labelled(namespace("shop"), map[string]string{"tier": "prod"}),
			labelled(namespace("payments"), map[string]string{"tier": "pci"}),
			labelled(namespace("envoy-gateway-system"), map[string]string{"tier": "edge"}),
			ownedPod(labelled(pod("shop", "frontend-0", "worker-1", "10.244.1.5"), map[string]string{"app": "frontend"}),
				controller("apps/v1", "StatefulSet", "frontend")),
			ownedPod(labelled(pod("payments", "api-0", "worker-2", "10.244.2.9"), map[string]string{"app": "api"}),
				controller("apps/v1", "StatefulSet", "api")),
			ownedPod(labelled(pod("envoy-gateway-system", "envoy-default-0", "worker-3", "127.0.0.1"), map[string]string{"app": "envoy"}),
				controller("apps/v1", "StatefulSet", "envoy-default")),
		),
	)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "envoy-default-0", NodeCluster: "envoy-default", LogName: "eg/auspex"})
	start := harness.Epoch.Add(891 * time.Millisecond)

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		ProtocolVersion: datav3.HTTPAccessLogEntry_HTTP2,
		CommonProperties: &datav3.AccessLogCommon{
			StartTime:                        timestamppb.New(start),
			Duration:                         durationpb.New(1234567 * time.Microsecond),
			TimeToFirstUpstreamRxByte:        durationpb.New(42900 * time.Microsecond),
			DownstreamRemoteAddress:          harness.SocketAddress("89.160.20.130", 50000),
			DownstreamDirectRemoteAddress:    harness.SocketAddress("10.244.1.5", 5555),
			DownstreamLocalAddress:           harness.SocketAddress("2001:db8::9", 10443),
			UpstreamRemoteAddress:            harness.SocketAddress("10.244.2.9", 8080),
			UpstreamCluster:                  "httproute/shop/storefront/rule/0",
			RouteName:                        "httproute/shop/storefront/rule/0/match/0/shop_example_com",
			UpstreamTransportFailureReason:   "delayed connect error: 111",
			DownstreamTransportFailureReason: "TLS_error:|268435581:SSL routines",
			ConnectionTerminationDetails:     "overload",
			AccessLogType:                    datav3.AccessLogType_DownstreamEnd,
			UpstreamRequestAttemptCount:      2,
			ResponseFlags:                    &datav3.ResponseFlags{NoHealthyUpstream: true, DownstreamRemoteReset: true},
			TlsProperties: &datav3.TLSProperties{
				TlsVersion:     datav3.TLSProperties_TLSv1_3,
				TlsCipherSuite: wrapperspb.UInt32(0x1301),
				TlsSniHostname: "shop.example.com",
				Ja3Fingerprint: "769,47-53,0-10-11,23-24,0",
				PeerCertificateProperties: &datav3.TLSProperties_CertificateProperties{
					Subject: "CN=client,O=Example",
					Issuer:  "CN=Example CA",
					SubjectAltName: []*datav3.TLSProperties_CertificateProperties_SubjectAltName{
						{San: &datav3.TLSProperties_CertificateProperties_SubjectAltName_Uri{Uri: "spiffe://example/client"}},
						{San: &datav3.TLSProperties_CertificateProperties_SubjectAltName_Uri{Uri: "urn:example:2"}},
					},
				},
			},
			Metadata: &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{
				"envoy.filters.http.ext_authz": mustStruct(t, map[string]any{"decision": "deny", "score": 7}),
			}},
		},
		Request: &datav3.HTTPRequestProperties{
			RequestMethod:       corev3.RequestMethod_GET,
			Scheme:              "https",
			Authority:           "shop.example.com",
			Path:                "/search?q=boots&page=2",
			UserAgent:           "curl/8.9.0",
			Referer:             "https://example.com/",
			ForwardedFor:        "89.160.20.130, 10.244.1.5",
			RequestId:           "b6f0c5d2-7e0b-4a52-9d0e-0b1d1e9f0a11",
			RequestHeadersBytes: 300,
			RequestBodyBytes:    20,
			RequestHeaders:      map[string]string{"traceparent": "00-abc-def-01", "origin": "https://example.com"},
		},
		Response: &datav3.HTTPResponseProperties{
			ResponseCode:         wrapperspb.UInt32(503),
			ResponseCodeDetails:  "upstream_reset_before_response_started{remote_reset}",
			ResponseHeadersBytes: 150,
			ResponseBodyBytes:    4000,
			ResponseHeaders:      map[string]string{"content-type": "text/html"},
		},
	})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	assertColumns(t, h, map[string]string{
		"cluster":          h.Cluster,
		"entry_type":       "http",
		"timestamp":        start.Format("2006-01-02 15:04:05.000"),
		"duration_ms":      "1234",
		"upstream_ttfb_ms": "42",

		"client_address":   "::ffff:89.160.20.130",
		"client_port":      "50000",
		"peer_address":     "::ffff:10.244.1.5",
		"peer_port":        "5555",
		"local_address":    "2001:db8::9",
		"local_port":       "10443",
		"upstream_address": "::ffff:10.244.2.9",
		"upstream_port":    "8080",

		"client_country":         "SE",
		"client_subdivision":     "Östergötland County",
		"client_city":            "Linköping",
		"client_latitude":        "58.4167",
		"client_longitude":       "15.6167",
		"client_accuracy_radius": "76",
		"client_asn":             "29518",
		"client_as_org":          "Bredband2 AB",

		"protocol":              "HTTP/2",
		"method":                "GET",
		"scheme":                "https",
		"authority":             "shop.example.com",
		"path":                  "/search",
		"query":                 "q=boots&page=2",
		"user_agent":            "curl/8.9.0",
		"referer":               "https://example.com/",
		"forwarded_for":         "89.160.20.130, 10.244.1.5",
		"request_id":            "b6f0c5d2-7e0b-4a52-9d0e-0b1d1e9f0a11",
		"response_code":         "503",
		"response_code_details": "upstream_reset_before_response_started{remote_reset}",
		"request_headers":       "{'origin':'https://example.com','traceparent':'00-abc-def-01'}",
		"response_headers":      "{'content-type':'text/html'}",

		"bytes_received": "320",
		"bytes_sent":     "4150",

		"response_flags":                      "['UH','DR']",
		"upstream_transport_failure_reason":   "delayed connect error: 111",
		"downstream_transport_failure_reason": "TLS_error:|268435581:SSL routines",
		"connection_termination_details":      "overload",
		"access_log_type":                     "DownstreamEnd",
		"upstream_attempts":                   "2",

		"tls_version":       "TLSv1.3",
		"tls_cipher":        "TLS_AES_128_GCM_SHA256",
		"tls_sni":           "shop.example.com",
		"tls_ja3":           "769,47-53,0-10-11,23-24,0",
		"tls_peer_subject":  "CN=client,O=Example",
		"tls_peer_issuer":   "CN=Example CA",
		"tls_peer_uri_sans": "['spiffe://example/client','urn:example:2']",

		"route_name":          "httproute/shop/storefront/rule/0/match/0/shop_example_com",
		"upstream_cluster":    "httproute/shop/storefront/rule/0",
		"route_kind":          "httproute",
		"route_namespace":     "shop",
		"route_name_short":    "storefront",
		"source_node_id":      "envoy-default-0",
		"source_node_cluster": "envoy-default",
		"source_log_name":     "eg/auspex",

		"dynamic_metadata": "{'envoy.filters.http.ext_authz.decision':'deny','envoy.filters.http.ext_authz.score':'7'}",

		"downstream_kind":             "pod",
		"downstream_namespace":        "shop",
		"downstream_pod":              "frontend-0",
		"downstream_node":             "worker-1",
		"downstream_owner_kind":       "StatefulSet",
		"downstream_owner_name":       "frontend",
		"downstream_pod_labels":       "{'app':'frontend'}",
		"downstream_namespace_labels": "{'tier':'prod'}",

		"upstream_kind":             "pod",
		"upstream_namespace":        "payments",
		"upstream_pod":              "api-0",
		"upstream_node":             "worker-2",
		"upstream_owner_kind":       "StatefulSet",
		"upstream_owner_name":       "api",
		"upstream_pod_labels":       "{'app':'api'}",
		"upstream_namespace_labels": "{'tier':'pci'}",

		"gateway_kind":             "pod",
		"gateway_namespace":        "envoy-gateway-system",
		"gateway_pod":              "envoy-default-0",
		"gateway_node":             "worker-3",
		"gateway_owner_kind":       "StatefulSet",
		"gateway_owner_name":       "envoy-default",
		"gateway_pod_labels":       "{'app':'envoy'}",
		"gateway_namespace_labels": "{'tier':'edge'}",
	})
}

// assertColumns compares every column of the harness's only row, as
// ClickHouse renders it with toString, against want. Maps are sorted by key.
func assertColumns(t *testing.T, h *harness.Harness, want map[string]string) {
	t.Helper()
	fields := reflect.TypeFor[row.Row]()
	exprs := make([]string, 0, fields.NumField())
	for f := range fields.Fields() {
		column := f.Tag.Get("ch")
		if f.Type.Kind() == reflect.Map {
			column = "mapSort(" + column + ")"
		}
		exprs = append(exprs, "toString("+column+")")
	}
	var got []string
	h.ClickHouse.QueryRow(t, fmt.Sprintf("SELECT [%s] FROM auspex.access_logs WHERE cluster = ?", strings.Join(exprs, ", ")),
		[]any{h.Cluster}, &got)

	for i, column := range row.Columns {
		w, ok := want[column]
		if !ok {
			t.Errorf("no expectation for column %s = %q", column, got[i])
			continue
		}
		if got[i] != w {
			t.Errorf("%s = %q, want %q", column, got[i], w)
		}
	}
	if len(want) != len(row.Columns) {
		t.Errorf("expected %d columns, the Enriched Access Log has %d", len(want), len(row.Columns))
	}
}

func mustStruct(t *testing.T, fields map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(fields)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func assertEqual[T comparable](t *testing.T, field string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}

func assertDeepEqual(t *testing.T, field string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}
