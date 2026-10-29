package enrichment_test

import (
	"fmt"
	"log/slog"
	"net/netip"
	"reflect"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/enrichment"
	"github.com/deepworx/auspex/internal/metrics"
	"github.com/deepworx/auspex/internal/row"
)

const cluster = "test-cluster"

var start = time.Date(2026, 3, 4, 5, 6, 7, 891_000_000, time.UTC)

// enriching is an Enrichment under test with its accounting metrics.
type enriching struct {
	*enrichment.Enrichment
	received prometheus.Counter
	registry *prometheus.Registry
}

func newEnrichment(metadataNamespaces []string, enrichers ...enrich.Enricher) enriching {
	reg := prometheus.NewRegistry()
	received := metrics.NewReceived(reg)
	e := enrichment.New(cluster, metadataNamespaces, enrichers, received, metrics.NewDropped(reg), slog.New(slog.DiscardHandler))
	return enriching{Enrichment: e, received: received, registry: reg}
}

// droppedInvalid returns auspex_entries_dropped_total{reason="invalid"}.
func (e enriching) droppedInvalid(t *testing.T) float64 {
	t.Helper()
	families, err := e.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != "auspex_entries_dropped_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "reason" && l.GetValue() == metrics.DropInvalid {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	t.Fatal(`auspex_entries_dropped_total{reason="invalid"} is not registered`)
	return 0
}

// enrichAll runs msgs through one Enrichment Stream from peer.
func enrichAll(e *enrichment.Enrichment, peer netip.Addr, msgs ...*alsv3.StreamAccessLogsMessage) []row.Row {
	stream := e.Open(peer)
	var rows []row.Row
	for _, msg := range msgs {
		for _, r := range stream.Enrich(msg) {
			rows = append(rows, *r)
		}
	}
	return rows
}

func identifier(nodeID, nodeCluster, logName string) *alsv3.StreamAccessLogsMessage_Identifier {
	return &alsv3.StreamAccessLogsMessage_Identifier{
		Node:    &corev3.Node{Id: nodeID, Cluster: nodeCluster},
		LogName: logName,
	}
}

var gateway = identifier("gw-pod", "envoy-default", "eg/auspex")

func httpLogs(id *alsv3.StreamAccessLogsMessage_Identifier, entries ...*datav3.HTTPAccessLogEntry) *alsv3.StreamAccessLogsMessage {
	return &alsv3.StreamAccessLogsMessage{
		Identifier: id,
		LogEntries: &alsv3.StreamAccessLogsMessage_HttpLogs{
			HttpLogs: &alsv3.StreamAccessLogsMessage_HTTPAccessLogEntries{LogEntry: entries},
		},
	}
}

func tcpLogs(id *alsv3.StreamAccessLogsMessage_Identifier, entries ...*datav3.TCPAccessLogEntry) *alsv3.StreamAccessLogsMessage {
	return &alsv3.StreamAccessLogsMessage{
		Identifier: id,
		LogEntries: &alsv3.StreamAccessLogsMessage_TcpLogs{
			TcpLogs: &alsv3.StreamAccessLogsMessage_TCPAccessLogEntries{LogEntry: entries},
		},
	}
}

func socketAddress(ip string, port uint32) *corev3.Address {
	return &corev3.Address{Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{
		Address:       ip,
		PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: port},
	}}}
}

// common returns entry properties holding only the start time.
func common() *datav3.AccessLogCommon {
	return &datav3.AccessLogCommon{StartTime: timestamppb.New(start)}
}

func httpEntry(c *datav3.AccessLogCommon) *datav3.HTTPAccessLogEntry {
	return &datav3.HTTPAccessLogEntry{CommonProperties: c}
}

// mapped addresses an IP the way the Enriched Access Log stores it.
func mapped(ip string) netip.Addr {
	return netip.AddrFrom16(netip.MustParseAddr(ip).As16())
}

// want returns the Enriched Access Log of a minimal HTTP entry from the
// gateway identifier, changed by edits.
func want(edits ...func(*row.Row)) row.Row {
	r := row.New()
	r.Cluster = cluster
	r.Timestamp = start
	r.ClientAddress = netip.IPv6Unspecified()
	r.PeerAddress = netip.IPv6Unspecified()
	r.LocalAddress = netip.IPv6Unspecified()
	r.UpstreamAddress = netip.IPv6Unspecified()
	r.SourceNodeID = "gw-pod"
	r.SourceNodeCluster = "envoy-default"
	r.SourceLogName = "eg/auspex"
	for _, edit := range edits {
		edit(&r)
	}
	return r
}

// assertRows reports every column that differs, by name.
func assertRows(t *testing.T, got, want []row.Row) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d:\n%+v", len(got), len(want), got)
	}
	for i := range want {
		g, w := reflect.ValueOf(got[i]), reflect.ValueOf(want[i])
		for f := range g.NumField() {
			if !reflect.DeepEqual(g.Field(f).Interface(), w.Field(f).Interface()) {
				t.Errorf("row %d %s = %v, want %v", i, g.Type().Field(f).Tag.Get("ch"), g.Field(f), w.Field(f))
			}
		}
	}
}

func TestHTTPEntryWithEveryFieldFillsEveryMappedColumn(t *testing.T) {
	t.Parallel()
	e := newEnrichment([]string{"envoy.filters.http.ext_authz"})

	got := enrichAll(e.Enrichment, netip.Addr{}, httpLogs(gateway, &datav3.HTTPAccessLogEntry{
		ProtocolVersion: datav3.HTTPAccessLogEntry_HTTP2,
		CommonProperties: &datav3.AccessLogCommon{
			StartTime:                        timestamppb.New(start),
			Duration:                         durationpb.New(1234567 * time.Microsecond),
			TimeToFirstUpstreamRxByte:        durationpb.New(42900 * time.Microsecond),
			DownstreamRemoteAddress:          socketAddress("198.51.100.20", 50000),
			DownstreamDirectRemoteAddress:    socketAddress("10.0.0.5", 5555),
			DownstreamLocalAddress:           socketAddress("10.0.1.9", 10443),
			UpstreamRemoteAddress:            socketAddress("2001:db8::1", 8080),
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
			Metadata: &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{
				"envoy.filters.http.ext_authz": mustStruct(t, map[string]any{"decision": "deny"}),
			}},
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
			RequestHeaders:      map[string]string{"traceparent": "00-abc-def-01"},
		},
		Response: &datav3.HTTPResponseProperties{
			ResponseCode:         wrapperspb.UInt32(503),
			ResponseCodeDetails:  "upstream_reset_before_response_started{remote_reset}",
			ResponseHeadersBytes: 150,
			ResponseBodyBytes:    4000,
			ResponseHeaders:      map[string]string{"content-type": "text/html"},
		},
	}))

	assertRows(t, got, []row.Row{want(func(r *row.Row) {
		r.DurationMs = 1234
		r.UpstreamTTFBMs = 42
		r.ClientAddress, r.ClientPort = mapped("198.51.100.20"), 50000
		r.PeerAddress, r.PeerPort = mapped("10.0.0.5"), 5555
		r.LocalAddress, r.LocalPort = mapped("10.0.1.9"), 10443
		r.UpstreamAddress, r.UpstreamPort = mapped("2001:db8::1"), 8080
		r.Protocol = "HTTP/2"
		r.Method = "GET"
		r.Scheme = "https"
		r.Authority = "shop.example.com"
		r.Path, r.Query = "/search", "q=boots&page=2"
		r.UserAgent = "curl/8.9.0"
		r.Referer = "https://example.com/"
		r.ForwardedFor = "198.51.100.20, 10.0.0.5"
		r.RequestID = "b6f0c5d2-7e0b-4a52-9d0e-0b1d1e9f0a11"
		r.ResponseCode = 503
		r.ResponseCodeDetails = "upstream_reset_before_response_started{remote_reset}"
		r.RequestHeaders = map[string]string{"traceparent": "00-abc-def-01"}
		r.ResponseHeaders = map[string]string{"content-type": "text/html"}
		r.BytesReceived, r.BytesSent = 320, 4150
		r.ResponseFlags = []string{"UH", "UR", "UAEX", "DR"}
		r.UpstreamTransportFailureReason = "delayed connect error: 111"
		r.DownstreamTransportFailureReason = "TLS_error:|268435581:SSL routines"
		r.ConnectionTerminationDetails = "overload"
		r.AccessLogType = "DownstreamEnd"
		r.UpstreamAttempts = 2
		r.TLSVersion = "TLSv1.3"
		r.TLSCipher = "TLS_AES_128_GCM_SHA256"
		r.TLSSNI = "shop.example.com"
		r.TLSJA3 = "769,47-53,0-10-11,23-24,0"
		r.TLSPeerSubject = "CN=client,O=Example"
		r.TLSPeerIssuer = "CN=Example CA"
		r.TLSPeerURISANs = []string{"spiffe://example/client", "urn:example:2"}
		r.RouteName = "httproute/shop/storefront/rule/0/match/0/shop_example_com"
		r.UpstreamCluster = "httproute/shop/storefront/rule/0"
		r.RouteKind, r.RouteNamespace, r.RouteNameShort = "httproute", "shop", "storefront"
		r.DynamicMetadata = map[string]string{"envoy.filters.http.ext_authz.decision": "deny"}
	})})
}

func TestAccessLogEntriesBecomeEnrichedAccessLogs(t *testing.T) {
	t.Parallel()
	route := func(name, kind, namespace, short string) (*datav3.HTTPAccessLogEntry, row.Row) {
		c := common()
		c.RouteName = name
		return httpEntry(c), want(func(r *row.Row) {
			r.RouteName = name
			r.RouteKind, r.RouteNamespace, r.RouteNameShort = kind, namespace, short
		})
	}
	routeCases := [][4]string{
		{"httproute/shop/storefront/rule/0/match/0/shop_example_com", "httproute", "shop", "storefront"},
		{"grpcroute/payments/ledger/rule/1/match/0/*", "grpcroute", "payments", "ledger"},
		{"tcproute/db/postgres/rule/-1", "tcproute", "db", "postgres"},
		{"tlsroute/vault/api/rule/-1", "tlsroute", "vault", "api"},
		{"my-custom-route", "", "", ""},
		{"httproute/shop/storefront", "", "", ""},
		{"httproute//storefront/rule/0", "", "", ""},
	}
	var routeEntries []*datav3.HTTPAccessLogEntry
	var routeRows []row.Row
	for _, c := range routeCases {
		entry, r := route(c[0], c[1], c[2], c[3])
		routeEntries = append(routeEntries, entry)
		routeRows = append(routeRows, r)
	}

	withMetadata := common()
	withMetadata.Metadata = &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{
		"envoy.filters.http.ext_authz": mustStruct(t, map[string]any{"decision": "deny", "score": 7, "trusted": false, "rules": []any{"a"}}),
		"envoy.filters.http.jwt_authn": mustStruct(t, map[string]any{"sub": "alice"}),
	}}

	tcp := common()
	tcp.DownstreamRemoteAddress = socketAddress("198.51.100.20", 50000)
	tcp.RouteName = "tlsroute/vault/api/rule/-1"
	tcp.AccessLogType = datav3.AccessLogType_TcpConnectionEnd
	tcp.TlsProperties = &datav3.TLSProperties{TlsSniHostname: "vault.example.com"}

	unknownTLS := common()
	unknownTLS.TlsProperties = &datav3.TLSProperties{TlsCipherSuite: wrapperspb.UInt32(0x10000)}

	saturated := common()
	saturated.Duration = durationpb.New(-time.Second)
	saturated.TimeToFirstUpstreamRxByte = durationpb.New(100 * 24 * time.Hour)
	saturated.UpstreamRequestAttemptCount = 1000

	pipe := common()
	pipe.DownstreamRemoteAddress = &corev3.Address{Address: &corev3.Address_Pipe{Pipe: &corev3.Pipe{Path: "/run/envoy.sock"}}}

	invalidIP := common()
	invalidIP.DownstreamRemoteAddress = socketAddress("not-an-ip", 1)
	invalidPort := common()
	invalidPort.UpstreamRemoteAddress = socketAddress("10.0.0.1", 70000)
	valid := common()
	valid.RouteName = "valid"

	cases := []struct {
		name               string
		metadataNamespaces []string
		msgs               []*alsv3.StreamAccessLogsMessage
		want               []row.Row
	}{
		{
			name: "entry without optional fields keeps type defaults",
			msgs: []*alsv3.StreamAccessLogsMessage{httpLogs(gateway, httpEntry(common()))},
			want: []row.Row{want()},
		},
		{
			name: "TCP entry counts downstream bytes",
			msgs: []*alsv3.StreamAccessLogsMessage{tcpLogs(gateway, &datav3.TCPAccessLogEntry{
				CommonProperties:     tcp,
				ConnectionProperties: &datav3.ConnectionProperties{ReceivedBytes: 1200, SentBytes: 98000},
			})},
			want: []row.Row{want(func(r *row.Row) {
				r.EntryType = row.EntryTypeTCP
				r.Protocol = "tcp"
				r.ClientAddress, r.ClientPort = mapped("198.51.100.20"), 50000
				r.AccessLogType = "TcpConnectionEnd"
				r.TLSSNI = "vault.example.com"
				r.RouteName = "tlsroute/vault/api/rule/-1"
				r.RouteKind, r.RouteNamespace, r.RouteNameShort = "tlsroute", "vault", "api"
				r.BytesReceived, r.BytesSent = 1200, 98000
			})},
		},
		{
			name: "route name parses the Envoy Gateway format only",
			msgs: []*alsv3.StreamAccessLogsMessage{httpLogs(gateway, routeEntries...)},
			want: routeRows,
		},
		{
			name:               "only allowlisted dynamic metadata is kept",
			metadataNamespaces: []string{"envoy.filters.http.ext_authz"},
			msgs:               []*alsv3.StreamAccessLogsMessage{httpLogs(gateway, httpEntry(withMetadata))},
			want: []row.Row{want(func(r *row.Row) {
				r.DynamicMetadata = map[string]string{
					"envoy.filters.http.ext_authz.decision": "deny",
					"envoy.filters.http.ext_authz.score":    "7",
					"envoy.filters.http.ext_authz.trusted":  "false",
					"envoy.filters.http.ext_authz.rules":    `["a"]`,
				}
			})},
		},
		{
			name: "dynamic metadata is dropped without allowlist",
			msgs: []*alsv3.StreamAccessLogsMessage{httpLogs(gateway, httpEntry(withMetadata))},
			want: []row.Row{want()},
		},
		{
			name: "unknown TLS cipher suite stays empty",
			msgs: []*alsv3.StreamAccessLogsMessage{httpLogs(gateway, httpEntry(unknownTLS))},
			want: []row.Row{want()},
		},
		{
			name: "durations and attempts saturate at the column range",
			msgs: []*alsv3.StreamAccessLogsMessage{httpLogs(gateway, httpEntry(saturated))},
			want: []row.Row{want(func(r *row.Row) {
				r.UpstreamTTFBMs = 4294967295
				r.UpstreamAttempts = 255
			})},
		},
		{
			name: "non-socket address keeps the defaults",
			msgs: []*alsv3.StreamAccessLogsMessage{httpLogs(gateway, httpEntry(pipe))},
			want: []row.Row{want()},
		},
		{
			name: "identifier of the first message applies to later messages",
			msgs: []*alsv3.StreamAccessLogsMessage{
				httpLogs(gateway, httpEntry(common())),
				tcpLogs(nil, &datav3.TCPAccessLogEntry{CommonProperties: common()}),
				httpLogs(identifier("other", "other", "other"), httpEntry(common())),
			},
			want: []row.Row{want(), want(func(r *row.Row) {
				r.EntryType = row.EntryTypeTCP
				r.Protocol = "tcp"
			}), want()},
		},
		{
			name: "first message without identifier leaves the Log Source empty",
			msgs: []*alsv3.StreamAccessLogsMessage{
				httpLogs(nil, httpEntry(common())),
				httpLogs(gateway, httpEntry(common())),
			},
			want: []row.Row{want(func(r *row.Row) {
				r.SourceNodeID, r.SourceNodeCluster, r.SourceLogName = "", "", ""
			}), want(func(r *row.Row) {
				r.SourceNodeID, r.SourceNodeCluster, r.SourceLogName = "", "", ""
			})},
		},
		{
			name: "invalid entries are dropped",
			msgs: []*alsv3.StreamAccessLogsMessage{
				httpLogs(gateway, httpEntry(invalidIP), httpEntry(valid)),
				tcpLogs(nil, &datav3.TCPAccessLogEntry{CommonProperties: invalidPort}),
			},
			want: []row.Row{want(func(r *row.Row) { r.RouteName = "valid" })},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnrichment(tc.metadataNamespaces)
			assertRows(t, enrichAll(e.Enrichment, netip.Addr{}, tc.msgs...), tc.want)
		})
	}
}

func TestEveryEntryCountsAsReceivedAndInvalidOnesAsDropped(t *testing.T) {
	t.Parallel()
	e := newEnrichment(nil)
	invalid := common()
	invalid.DownstreamRemoteAddress = socketAddress("not-an-ip", 1)

	rows := enrichAll(e.Enrichment, netip.Addr{},
		httpLogs(gateway, httpEntry(invalid), httpEntry(common())),
		tcpLogs(nil, &datav3.TCPAccessLogEntry{CommonProperties: invalid}, &datav3.TCPAccessLogEntry{CommonProperties: common()}),
		httpLogs(nil),
	)

	if len(rows) != 2 {
		t.Errorf("got %d rows, want 2", len(rows))
	}
	var received dto.Metric
	if err := e.received.Write(&received); err != nil {
		t.Fatal(err)
	}
	if got := received.GetCounter().GetValue(); got != 4 {
		t.Errorf("received = %v, want 4", got)
	}
	if got := e.droppedInvalid(t); got != 2 {
		t.Errorf("dropped invalid = %v, want 2", got)
	}
}

// recorder is an enricher that records the streams it is opened for and
// marks each row it enriches with its name.
type recorder struct {
	name    string
	streams []enrich.Stream
}

func (r *recorder) ForStream(st enrich.Stream) enrich.StreamEnricher {
	r.streams = append(r.streams, st)
	return recordingStream{recorder: r, stream: len(r.streams)}
}

type recordingStream struct {
	recorder *recorder
	stream   int
}

func (s recordingStream) Enrich(r *row.Row) {
	r.GatewayPod += fmt.Sprintf("%s%d;", s.recorder.name, s.stream)
}

func TestEnrichersRunInOrderAndOncePerStream(t *testing.T) {
	t.Parallel()
	first, second := &recorder{name: "a"}, &recorder{name: "b"}
	e := newEnrichment(nil, first, second)
	peer := netip.MustParseAddr("10.244.0.7")

	got := enrichAll(e.Enrichment, peer,
		httpLogs(gateway, httpEntry(common())),
		httpLogs(identifier("other", "", ""), httpEntry(common())),
	)
	got = append(got, enrichAll(e.Enrichment, netip.Addr{}, httpLogs(identifier("gw-2", "", ""), httpEntry(common())))...)

	pods := make([]string, len(got))
	for i, r := range got {
		pods[i] = r.GatewayPod
	}
	if want := []string{"a1;b1;", "a1;b1;", "a2;b2;"}; !reflect.DeepEqual(pods, want) {
		t.Errorf("enricher marks = %q, want %q", pods, want)
	}
	wantStreams := []enrich.Stream{{Peer: peer, NodeID: "gw-pod"}, {NodeID: "gw-2"}}
	for _, r := range []*recorder{first, second} {
		if !reflect.DeepEqual(r.streams, wantStreams) {
			t.Errorf("enricher %s opened for %+v, want %+v", r.name, r.streams, wantStreams)
		}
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
