package harness

import (
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Identifier is the Log Source identifier Envoy sends on the first message
// of a stream.
type Identifier struct {
	NodeID      string
	NodeCluster string
	LogName     string
}

// Stream is a real ALS client stream to the service, behaving like Envoy:
// the identifier goes only on the first message.
type Stream struct {
	client     alsv3.AccessLogService_StreamAccessLogsClient
	identifier *alsv3.StreamAccessLogsMessage_Identifier
}

// OpenStream dials the service's ALS listener and opens a stream. Without
// dial options the connection is plaintext.
func (h *Harness) OpenStream(t testing.TB, id Identifier, dialOpts ...grpc.DialOption) *Stream {
	t.Helper()
	if len(dialOpts) == 0 {
		dialOpts = []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	}
	conn, err := grpc.NewClient(h.service.ALSAddr().String(), dialOpts...)
	if err != nil {
		t.Fatalf("dial ALS: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client, err := alsv3.NewAccessLogServiceClient(conn).StreamAccessLogs(t.Context())
	if err != nil {
		t.Fatalf("open ALS stream: %v", err)
	}
	return &Stream{
		client: client,
		identifier: &alsv3.StreamAccessLogsMessage_Identifier{
			Node:    &corev3.Node{Id: id.NodeID, Cluster: id.NodeCluster},
			LogName: id.LogName,
		},
	}
}

// SendHTTP sends the entries as one http_logs message.
func (s *Stream) SendHTTP(t testing.TB, entries ...*datav3.HTTPAccessLogEntry) {
	t.Helper()
	s.send(t, &alsv3.StreamAccessLogsMessage{
		LogEntries: &alsv3.StreamAccessLogsMessage_HttpLogs{
			HttpLogs: &alsv3.StreamAccessLogsMessage_HTTPAccessLogEntries{LogEntry: entries},
		},
	})
}

// SendTCP sends the entries as one tcp_logs message.
func (s *Stream) SendTCP(t testing.TB, entries ...*datav3.TCPAccessLogEntry) {
	t.Helper()
	s.send(t, &alsv3.StreamAccessLogsMessage{
		LogEntries: &alsv3.StreamAccessLogsMessage_TcpLogs{
			TcpLogs: &alsv3.StreamAccessLogsMessage_TCPAccessLogEntries{LogEntry: entries},
		},
	})
}

func (s *Stream) send(t testing.TB, msg *alsv3.StreamAccessLogsMessage) {
	t.Helper()
	msg.Identifier, s.identifier = s.identifier, nil
	if err := s.client.Send(msg); err != nil {
		t.Fatalf("send ALS message: %v", err)
	}
}

// Close half-closes the stream and returns the status the server ended it
// with (nil for OK).
func (s *Stream) Close() error {
	_, err := s.client.CloseAndRecv()
	return err
}

// SocketAddress builds an Envoy socket address.
func SocketAddress(ip string, port uint32) *corev3.Address {
	return &corev3.Address{Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{
		Address:       ip,
		PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: port},
	}}}
}
