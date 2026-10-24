package e2e

import (
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/deepworx/auspex/internal/harness"
)

func TestHTTPEntryLandsInClickHouse(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{
		NodeID:      "envoy-default-gw-6f7d9c-abcde",
		NodeCluster: "envoy-default",
		LogName:     "envoy-gateway-system/auspex",
	})
	start := time.Date(2026, 3, 4, 5, 6, 7, 891_000_000, time.UTC)

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{
			StartTime:                     timestamppb.New(start),
			DownstreamRemoteAddress:       harness.SocketAddress("203.0.113.7", 41234),
			DownstreamDirectRemoteAddress: harness.SocketAddress("10.0.0.5", 5555),
			DownstreamLocalAddress:        harness.SocketAddress("10.0.1.9", 10080),
			UpstreamRemoteAddress:         harness.SocketAddress("2001:db8::1", 8080),
		},
		Request: &datav3.HTTPRequestProperties{
			RequestMethod: corev3.RequestMethod_POST,
			Authority:     "app.example.com",
			Path:          "/api/v1/items",
		},
		Response: &datav3.HTTPResponseProperties{ResponseCode: wrapperspb.UInt32(201)},
	})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)

	var (
		entryType, client, peer, local, upstream string
		method, authority, path                  string
		timestamp                                time.Time
		clientPort, peerPort, localPort          uint16
		upstreamPort, responseCode               uint16
		nodeID, nodeCluster, logName             string
	)
	h.ClickHouse.QueryRow(t, `
		SELECT entry_type, timestamp,
		       toString(client_address), client_port, toString(peer_address), peer_port,
		       toString(local_address), local_port, toString(upstream_address), upstream_port,
		       method, authority, path, response_code,
		       source_node_id, source_node_cluster, source_log_name
		FROM auspex.access_logs WHERE cluster = ?`, []any{h.Cluster},
		&entryType, &timestamp,
		&client, &clientPort, &peer, &peerPort,
		&local, &localPort, &upstream, &upstreamPort,
		&method, &authority, &path, &responseCode,
		&nodeID, &nodeCluster, &logName)

	assertEqual(t, "entry_type", entryType, "http")
	assertEqual(t, "timestamp", timestamp.UTC(), start)
	assertEqual(t, "client_address", client, "::ffff:203.0.113.7")
	assertEqual(t, "client_port", clientPort, 41234)
	assertEqual(t, "peer_address", peer, "::ffff:10.0.0.5")
	assertEqual(t, "peer_port", peerPort, 5555)
	assertEqual(t, "local_address", local, "::ffff:10.0.1.9")
	assertEqual(t, "local_port", localPort, 10080)
	assertEqual(t, "upstream_address", upstream, "2001:db8::1")
	assertEqual(t, "upstream_port", upstreamPort, 8080)
	assertEqual(t, "method", method, "POST")
	assertEqual(t, "authority", authority, "app.example.com")
	assertEqual(t, "path", path, "/api/v1/items")
	assertEqual(t, "response_code", responseCode, 201)
	assertEqual(t, "source_node_id", nodeID, "envoy-default-gw-6f7d9c-abcde")
	assertEqual(t, "source_node_cluster", nodeCluster, "envoy-default")
	assertEqual(t, "source_log_name", logName, "envoy-gateway-system/auspex")
}

func TestStreamIdentifierAppliesToLaterMessages(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gateway-pod-1", LogName: "ns/proxy"})

	for range 3 {
		stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
			CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.New(harness.Epoch)},
		})
	}

	h.AwaitCount(t, 3, "SELECT count() FROM auspex.access_logs WHERE cluster = ? AND source_node_id = 'gateway-pod-1'", h.Cluster)
}

func TestHTTPEntryWithoutOptionalFieldsUsesTypeDefaults(t *testing.T) {
	t.Parallel()
	h := harness.New(t)
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gateway-pod-1"})

	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.New(harness.Epoch)},
	})

	h.AwaitCount(t, 1, `
		SELECT count() FROM auspex.access_logs
		WHERE cluster = ? AND client_address = '::' AND upstream_address = '::' AND upstream_port = 0
		  AND method = '' AND response_code = 0
		  AND downstream_kind = 'none' AND upstream_kind = 'none' AND gateway_kind = 'none'`, h.Cluster)
}

func assertEqual[T comparable](t *testing.T, field string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}
