package e2e

import (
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
)

func TestHTTPEntryWithEveryFieldRoundTrips(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-pod", NodeCluster: "envoy-default", LogName: "eg/auspex"})

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		ProtocolVersion: datav3.HTTPAccessLogEntry_HTTP2,
		CommonProperties: &datav3.AccessLogCommon{
			StartTime:                        timestamppb.New(harness.Epoch),
			Duration:                         durationpb.New(1234567 * time.Microsecond),
			TimeToFirstUpstreamRxByte:        durationpb.New(42900 * time.Microsecond),
			DownstreamRemoteAddress:          harness.SocketAddress("198.51.100.20", 50000),
			DownstreamDirectRemoteAddress:    harness.SocketAddress("10.0.0.5", 5555),
			DownstreamLocalAddress:           harness.SocketAddress("10.0.1.9", 10443),
			UpstreamRemoteAddress:            harness.SocketAddress("10.0.2.3", 8080),
			UpstreamCluster:                  "httproute/shop/storefront/rule/0",
			RouteName:                        "httproute/shop/storefront/rule/0/match/0/shop_example_com",
			UpstreamTransportFailureReason:   "delayed connect error: 111",
			DownstreamTransportFailureReason: "TLS_error:|268435581:SSL routines",
			ConnectionTerminationDetails:     "overload",
			AccessLogType:                    datav3.AccessLogType_DownstreamEnd,
			UpstreamRequestAttemptCount:      2,
			ResponseFlags: &datav3.ResponseFlags{
				NoHealthyUpstream:   true,
				UpstreamRemoteReset: true,
				UnauthorizedDetails: &datav3.ResponseFlags_Unauthorized{
					Reason: datav3.ResponseFlags_Unauthorized_EXTERNAL_SERVICE,
				},
				DownstreamRemoteReset: true,
			},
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
						{San: &datav3.TLSProperties_CertificateProperties_SubjectAltName_Dns{Dns: "client.example"}},
						{San: &datav3.TLSProperties_CertificateProperties_SubjectAltName_Uri{Uri: "urn:example:2"}},
					},
				},
			},
		},
		Request: &datav3.HTTPRequestProperties{
			RequestMethod:       corev3.RequestMethod_GET,
			Scheme:              "https",
			Authority:           "shop.example.com",
			Path:                "/search?q=boots&page=2",
			UserAgent:           "curl/8.9.0",
			Referer:             "https://example.com/",
			ForwardedFor:        "198.51.100.20, 10.0.0.5",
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

	var (
		entryType, protocol, scheme, path, query, userAgent, referer string
		forwardedFor, requestID, responseCodeDetails, client         string
		durationMs, ttfbMs                                           uint32
		bytesReceived, bytesSent                                     uint64
		requestHeaders, responseHeaders                              map[string]string
	)
	h.ClickHouse.QueryRow(t, `
		SELECT entry_type, protocol, scheme, path, query, user_agent, referer,
		       forwarded_for, request_id, response_code_details, toString(client_address),
		       duration_ms, upstream_ttfb_ms, bytes_received, bytes_sent,
		       request_headers, response_headers
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&entryType, &protocol, &scheme, &path, &query, &userAgent, &referer,
		&forwardedFor, &requestID, &responseCodeDetails, &client,
		&durationMs, &ttfbMs, &bytesReceived, &bytesSent,
		&requestHeaders, &responseHeaders)

	assertEqual(t, "entry_type", entryType, "http")
	assertEqual(t, "protocol", protocol, "HTTP/2")
	assertEqual(t, "scheme", scheme, "https")
	assertEqual(t, "path", path, "/search")
	assertEqual(t, "query", query, "q=boots&page=2")
	assertEqual(t, "user_agent", userAgent, "curl/8.9.0")
	assertEqual(t, "referer", referer, "https://example.com/")
	assertEqual(t, "forwarded_for", forwardedFor, "198.51.100.20, 10.0.0.5")
	assertEqual(t, "request_id", requestID, "b6f0c5d2-7e0b-4a52-9d0e-0b1d1e9f0a11")
	assertEqual(t, "response_code_details", responseCodeDetails, "upstream_reset_before_response_started{remote_reset}")
	assertEqual(t, "client_address", client, "::ffff:198.51.100.20")
	assertEqual(t, "duration_ms", durationMs, 1234)
	assertEqual(t, "upstream_ttfb_ms", ttfbMs, 42)
	assertEqual(t, "bytes_received", bytesReceived, 320)
	assertEqual(t, "bytes_sent", bytesSent, 4150)
	assertDeepEqual(t, "request_headers", requestHeaders, map[string]string{"traceparent": "00-abc-def-01", "origin": "https://example.com"})
	assertDeepEqual(t, "response_headers", responseHeaders, map[string]string{"content-type": "text/html"})

	var (
		responseFlags                                            []string
		upstreamFailure, downstreamFailure, termination, logType string
		attempts                                                 uint8
	)
	h.ClickHouse.QueryRow(t, `
		SELECT response_flags, upstream_transport_failure_reason, downstream_transport_failure_reason,
		       connection_termination_details, access_log_type, upstream_attempts
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&responseFlags, &upstreamFailure, &downstreamFailure, &termination, &logType, &attempts)

	assertDeepEqual(t, "response_flags", responseFlags, []string{"UH", "UR", "UAEX", "DR"})
	assertEqual(t, "upstream_transport_failure_reason", upstreamFailure, "delayed connect error: 111")
	assertEqual(t, "downstream_transport_failure_reason", downstreamFailure, "TLS_error:|268435581:SSL routines")
	assertEqual(t, "connection_termination_details", termination, "overload")
	assertEqual(t, "access_log_type", logType, "DownstreamEnd")
	assertEqual(t, "upstream_attempts", attempts, 2)

	var (
		tlsVersion, tlsCipher, tlsSNI, tlsJA3, peerSubject, peerIssuer string
		peerURISANs                                                    []string
	)
	h.ClickHouse.QueryRow(t, `
		SELECT tls_version, tls_cipher, tls_sni, tls_ja3, tls_peer_subject, tls_peer_issuer, tls_peer_uri_sans
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&tlsVersion, &tlsCipher, &tlsSNI, &tlsJA3, &peerSubject, &peerIssuer, &peerURISANs)

	assertEqual(t, "tls_version", tlsVersion, "TLSv1.3")
	assertEqual(t, "tls_cipher", tlsCipher, "TLS_AES_128_GCM_SHA256")
	assertEqual(t, "tls_sni", tlsSNI, "shop.example.com")
	assertEqual(t, "tls_ja3", tlsJA3, "769,47-53,0-10-11,23-24,0")
	assertEqual(t, "tls_peer_subject", peerSubject, "CN=client,O=Example")
	assertEqual(t, "tls_peer_issuer", peerIssuer, "CN=Example CA")
	assertDeepEqual(t, "tls_peer_uri_sans", peerURISANs, []string{"spiffe://example/client", "urn:example:2"})

	var routeName, upstreamCluster, routeKind, routeNamespace, routeNameShort string
	h.ClickHouse.QueryRow(t, `
		SELECT route_name, upstream_cluster, route_kind, route_namespace, route_name_short
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&routeName, &upstreamCluster, &routeKind, &routeNamespace, &routeNameShort)

	assertEqual(t, "route_name", routeName, "httproute/shop/storefront/rule/0/match/0/shop_example_com")
	assertEqual(t, "upstream_cluster", upstreamCluster, "httproute/shop/storefront/rule/0")
	assertEqual(t, "route_kind", routeKind, "httproute")
	assertEqual(t, "route_namespace", routeNamespace, "shop")
	assertEqual(t, "route_name_short", routeNameShort, "storefront")
}

func TestTCPEntryIsStoredAsTCPWithDownstreamBytes(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-pod"})

	stream.SendTCP(t, &datav3.TCPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{
			StartTime:               timestamppb.New(harness.Epoch),
			DownstreamRemoteAddress: harness.SocketAddress("198.51.100.20", 50000),
			RouteName:               "tlsroute/vault/api/rule/-1",
			AccessLogType:           datav3.AccessLogType_TcpConnectionEnd,
			TlsProperties:           &datav3.TLSProperties{TlsSniHostname: "vault.example.com"},
		},
		ConnectionProperties: &datav3.ConnectionProperties{ReceivedBytes: 1200, SentBytes: 98000},
	})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)

	var entryType, protocol, logType, sni, routeKind string
	var bytesReceived, bytesSent uint64
	h.ClickHouse.QueryRow(t, `
		SELECT entry_type, protocol, access_log_type, tls_sni, route_kind, bytes_received, bytes_sent
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&entryType, &protocol, &logType, &sni, &routeKind, &bytesReceived, &bytesSent)

	assertEqual(t, "entry_type", entryType, "tcp")
	assertEqual(t, "protocol", protocol, "tcp")
	assertEqual(t, "access_log_type", logType, "TcpConnectionEnd")
	assertEqual(t, "tls_sni", sni, "vault.example.com")
	assertEqual(t, "route_kind", routeKind, "tlsroute")
	assertEqual(t, "bytes_received", bytesReceived, 1200)
	assertEqual(t, "bytes_sent", bytesSent, 98000)
}

func TestRouteNameParsesEnvoyGatewayFormat(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-pod"})

	cases := []struct{ routeName, kind, namespace, short string }{
		{"httproute/shop/storefront/rule/0/match/0/shop_example_com", "httproute", "shop", "storefront"},
		{"grpcroute/payments/ledger/rule/1/match/0/*", "grpcroute", "payments", "ledger"},
		{"tcproute/db/postgres/rule/-1", "tcproute", "db", "postgres"},
		{"tlsroute/vault/api/rule/-1", "tlsroute", "vault", "api"},
		{"my-custom-route", "", "", ""},
		{"httproute/shop/storefront", "", "", ""},
	}
	var entries []*datav3.HTTPAccessLogEntry
	for _, c := range cases {
		entries = append(entries, &datav3.HTTPAccessLogEntry{CommonProperties: &datav3.AccessLogCommon{
			StartTime: timestamppb.New(harness.Epoch),
			RouteName: c.routeName,
		}})
	}
	stream.SendHTTP(t, entries...)

	h.AwaitCount(t, uint64(len(cases)), "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	for _, c := range cases {
		var kind, namespace, short string
		h.ClickHouse.QueryRow(t, `
			SELECT route_kind, route_namespace, route_name_short
			FROM auspex.access_logs WHERE cluster = ? AND route_name = ?`, []any{h.Cluster, c.routeName},
			&kind, &namespace, &short)
		assertEqual(t, c.routeName+" route_kind", kind, c.kind)
		assertEqual(t, c.routeName+" route_namespace", namespace, c.namespace)
		assertEqual(t, c.routeName+" route_name_short", short, c.short)
	}
}

func TestOnlyAllowlistedDynamicMetadataIsStored(t *testing.T) {
	t.Parallel()
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.DynamicMetadata.FilterNamespaces = []string{"envoy.filters.http.ext_authz"}
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-pod"})

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{CommonProperties: &datav3.AccessLogCommon{
		StartTime: timestamppb.New(harness.Epoch),
		Metadata: &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{
			"envoy.filters.http.ext_authz": mustStruct(t, map[string]any{"decision": "deny", "score": 7, "trusted": false}),
			"envoy.filters.http.jwt_authn": mustStruct(t, map[string]any{"sub": "alice"}),
		}},
	}})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	var metadata map[string]string
	h.ClickHouse.QueryRow(t, "SELECT dynamic_metadata FROM auspex.access_logs WHERE cluster = ?", []any{h.Cluster}, &metadata)
	assertDeepEqual(t, "dynamic_metadata", metadata, map[string]string{
		"envoy.filters.http.ext_authz.decision": "deny",
		"envoy.filters.http.ext_authz.score":    "7",
		"envoy.filters.http.ext_authz.trusted":  "false",
	})
}

func TestLaterMessagesCarryTheFirstMessagesIdentifier(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-pod", NodeCluster: "envoy-default", LogName: "eg/auspex"})
	common := func() *datav3.AccessLogCommon {
		return &datav3.AccessLogCommon{StartTime: timestamppb.New(harness.Epoch)}
	}

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{CommonProperties: common()})
	stream.SendTCP(t, &datav3.TCPAccessLogEntry{CommonProperties: common()})
	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{CommonProperties: common()})

	h.AwaitCount(t, 3, `
		SELECT count() FROM auspex.access_logs
		WHERE cluster = ? AND source_node_id = 'gw-pod' AND source_node_cluster = 'envoy-default'
		  AND source_log_name = 'eg/auspex'`, h.Cluster)
}

func TestMalformedEntryIsDroppedAsInvalid(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw-pod"})

	stream.SendHTTP(t,
		&datav3.HTTPAccessLogEntry{CommonProperties: &datav3.AccessLogCommon{
			StartTime:               timestamppb.New(harness.Epoch),
			DownstreamRemoteAddress: harness.SocketAddress("not-an-ip", 1),
		}},
		&datav3.HTTPAccessLogEntry{CommonProperties: &datav3.AccessLogCommon{
			StartTime: timestamppb.New(harness.Epoch),
			RouteName: "valid",
		}},
	)
	stream.SendTCP(t, &datav3.TCPAccessLogEntry{CommonProperties: &datav3.AccessLogCommon{
		StartTime:             timestamppb.New(harness.Epoch),
		UpstreamRemoteAddress: harness.SocketAddress("10.0.0.1", 70000),
	}})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
	_, body := h.AdminGet(t, "/metrics")
	if want := `auspex_entries_dropped_total{reason="invalid"} 2`; !strings.Contains(body, want) {
		t.Errorf("/metrics lacks %q", want)
	}
	if got := h.ClickHouse.Count(t, "SELECT count() FROM auspex.access_logs WHERE cluster = ? AND route_name = 'valid'", h.Cluster); got != 1 {
		t.Errorf("valid entry rows = %d, want 1", got)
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

func assertDeepEqual(t *testing.T, field string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}
