// Package row defines the Enriched Access Log as stored in the ClickHouse
// table (clickhouse.table, by default access_logs). Every field maps to one
// column via its `ch` tag; the sink inserts exactly these columns, by name.
package row

import (
	"net/netip"
	"reflect"
	"time"
)

// Entry types (column entry_type).
const (
	EntryTypeHTTP = "http"
	EntryTypeTCP  = "tcp"
)

// Workload kinds (columns *_kind).
const (
	KindNone       = "none"
	KindPod        = "pod"
	KindNode       = "node"
	KindUnresolved = "unresolved"
	KindExternal   = "external"
)

// Row is one Enriched Access Log. Build it with New so enum columns start at
// their schema defaults; every other zero value is the column's type default.
type Row struct {
	// Meta
	Cluster        string    `ch:"cluster"`
	EntryType      string    `ch:"entry_type"`
	Timestamp      time.Time `ch:"timestamp"`
	DurationMs     uint32    `ch:"duration_ms"`
	UpstreamTTFBMs uint32    `ch:"upstream_ttfb_ms"`

	// Addresses, IPv4 as IPv4-mapped IPv6
	ClientAddress   netip.Addr `ch:"client_address"`
	ClientPort      uint16     `ch:"client_port"`
	PeerAddress     netip.Addr `ch:"peer_address"`
	PeerPort        uint16     `ch:"peer_port"`
	LocalAddress    netip.Addr `ch:"local_address"`
	LocalPort       uint16     `ch:"local_port"`
	UpstreamAddress netip.Addr `ch:"upstream_address"`
	UpstreamPort    uint16     `ch:"upstream_port"`

	// Geo/ASN (Client Address only)
	ClientCountry        string  `ch:"client_country"`
	ClientSubdivision    string  `ch:"client_subdivision"`
	ClientCity           string  `ch:"client_city"`
	ClientLatitude       float32 `ch:"client_latitude"`
	ClientLongitude      float32 `ch:"client_longitude"`
	ClientAccuracyRadius uint16  `ch:"client_accuracy_radius"`
	ClientASN            uint32  `ch:"client_asn"`
	ClientASOrg          string  `ch:"client_as_org"`

	// HTTP
	Protocol            string            `ch:"protocol"`
	Method              string            `ch:"method"`
	Scheme              string            `ch:"scheme"`
	Authority           string            `ch:"authority"`
	Path                string            `ch:"path"`
	Query               string            `ch:"query"`
	UserAgent           string            `ch:"user_agent"`
	Referer             string            `ch:"referer"`
	ForwardedFor        string            `ch:"forwarded_for"`
	RequestID           string            `ch:"request_id"`
	ResponseCode        uint16            `ch:"response_code"`
	ResponseCodeDetails string            `ch:"response_code_details"`
	RequestHeaders      map[string]string `ch:"request_headers"`
	ResponseHeaders     map[string]string `ch:"response_headers"`

	// Bytes (downstream side)
	BytesReceived uint64 `ch:"bytes_received"`
	BytesSent     uint64 `ch:"bytes_sent"`

	// Outcome
	ResponseFlags                    []string `ch:"response_flags"`
	UpstreamTransportFailureReason   string   `ch:"upstream_transport_failure_reason"`
	DownstreamTransportFailureReason string   `ch:"downstream_transport_failure_reason"`
	ConnectionTerminationDetails     string   `ch:"connection_termination_details"`
	AccessLogType                    string   `ch:"access_log_type"`
	UpstreamAttempts                 uint8    `ch:"upstream_attempts"`

	// TLS (downstream)
	TLSVersion     string   `ch:"tls_version"`
	TLSCipher      string   `ch:"tls_cipher"`
	TLSSNI         string   `ch:"tls_sni"`
	TLSJA3         string   `ch:"tls_ja3"`
	TLSPeerSubject string   `ch:"tls_peer_subject"`
	TLSPeerIssuer  string   `ch:"tls_peer_issuer"`
	TLSPeerURISANs []string `ch:"tls_peer_uri_sans"`

	// Route and Log Source
	RouteName         string `ch:"route_name"`
	UpstreamCluster   string `ch:"upstream_cluster"`
	RouteKind         string `ch:"route_kind"`
	RouteNamespace    string `ch:"route_namespace"`
	RouteNameShort    string `ch:"route_name_short"`
	SourceNodeID      string `ch:"source_node_id"`
	SourceNodeCluster string `ch:"source_node_cluster"`
	SourceLogName     string `ch:"source_log_name"`

	// Dynamic metadata, flattened to <filter>.<key>
	DynamicMetadata map[string]string `ch:"dynamic_metadata"`

	// Downstream Workload
	DownstreamKind            string            `ch:"downstream_kind"`
	DownstreamNamespace       string            `ch:"downstream_namespace"`
	DownstreamPod             string            `ch:"downstream_pod"`
	DownstreamNode            string            `ch:"downstream_node"`
	DownstreamOwnerKind       string            `ch:"downstream_owner_kind"`
	DownstreamOwnerName       string            `ch:"downstream_owner_name"`
	DownstreamPodLabels       map[string]string `ch:"downstream_pod_labels"`
	DownstreamNamespaceLabels map[string]string `ch:"downstream_namespace_labels"`

	// Upstream Workload
	UpstreamKind            string            `ch:"upstream_kind"`
	UpstreamNamespace       string            `ch:"upstream_namespace"`
	UpstreamPod             string            `ch:"upstream_pod"`
	UpstreamNode            string            `ch:"upstream_node"`
	UpstreamOwnerKind       string            `ch:"upstream_owner_kind"`
	UpstreamOwnerName       string            `ch:"upstream_owner_name"`
	UpstreamPodLabels       map[string]string `ch:"upstream_pod_labels"`
	UpstreamNamespaceLabels map[string]string `ch:"upstream_namespace_labels"`

	// Gateway Workload
	GatewayKind            string            `ch:"gateway_kind"`
	GatewayNamespace       string            `ch:"gateway_namespace"`
	GatewayPod             string            `ch:"gateway_pod"`
	GatewayNode            string            `ch:"gateway_node"`
	GatewayOwnerKind       string            `ch:"gateway_owner_kind"`
	GatewayOwnerName       string            `ch:"gateway_owner_name"`
	GatewayPodLabels       map[string]string `ch:"gateway_pod_labels"`
	GatewayNamespaceLabels map[string]string `ch:"gateway_namespace_labels"`
}

// New returns a Row whose enum columns hold their schema defaults.
func New() Row {
	return Row{
		EntryType:      EntryTypeHTTP,
		DownstreamKind: KindNone,
		UpstreamKind:   KindNone,
		GatewayKind:    KindNone,
	}
}

// Columns lists every column name in field order.
var Columns = columnNames()

func columnNames() []string {
	t := reflect.TypeFor[Row]()
	names := make([]string, 0, t.NumField())
	for f := range t.Fields() {
		names = append(names, f.Tag.Get("ch"))
	}
	return names
}
