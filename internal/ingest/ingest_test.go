package ingest_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/enrichment"
	"github.com/deepworx/auspex/internal/ingest"
	"github.com/deepworx/auspex/internal/metrics"
	"github.com/deepworx/auspex/internal/row"
)

type queue struct {
	mu   sync.Mutex
	rows []*row.Row
}

func (q *queue) Enqueue(r *row.Row) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.rows = append(q.rows, r)
}

func (q *queue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.rows)
}

// heldStream returns msg from its first Recv only once release is closed,
// and io.EOF afterwards.
type heldStream struct {
	grpc.ServerStream
	ctx     context.Context
	msg     *alsv3.StreamAccessLogsMessage
	release chan struct{}
	once    sync.Once
}

func (s *heldStream) Context() context.Context { return s.ctx }

func (s *heldStream) Recv() (*alsv3.StreamAccessLogsMessage, error) {
	var msg *alsv3.StreamAccessLogsMessage
	s.once.Do(func() {
		<-s.release
		msg = s.msg
	})
	if msg != nil {
		return msg, nil
	}
	<-s.ctx.Done()
	return nil, io.EOF
}

func (s *heldStream) SendAndClose(*alsv3.StreamAccessLogsResponse) error { return nil }

func TestMessageReceivedAsStreamClosesIsEnqueued(t *testing.T) {
	reg := prometheus.NewRegistry()
	received := metrics.NewReceived(reg)
	q := &queue{}
	enriching := enrichment.New("test", nil, nil, received, metrics.NewDropped(reg), slog.New(slog.DiscardHandler))
	server := ingest.New(enriching, q, clocktesting.NewFakeClock(time.Now()), time.Hour, reg)
	ctx, endRPC := context.WithCancel(t.Context())
	stream := &heldStream{
		ctx:     ctx,
		release: make(chan struct{}),
		msg: &alsv3.StreamAccessLogsMessage{
			Identifier: &alsv3.StreamAccessLogsMessage_Identifier{LogName: "als"},
			LogEntries: &alsv3.StreamAccessLogsMessage_HttpLogs{HttpLogs: &alsv3.StreamAccessLogsMessage_HTTPAccessLogEntries{
				LogEntry: []*datav3.HTTPAccessLogEntry{{CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.Now()}}},
			}},
		},
	}

	server.CloseStreams()
	if err := server.StreamAccessLogs(stream); err != nil {
		t.Fatalf("StreamAccessLogs = %v, want nil", err)
	}
	endRPC()
	close(stream.release)

	deadline := time.Now().Add(5 * time.Second)
	for q.len() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("message returned by Recv after the stream closed was never enqueued")
		}
		time.Sleep(10 * time.Millisecond)
	}
	var m dto.Metric
	if err := received.Write(&m); err != nil {
		t.Fatal(err)
	}
	if got := m.GetCounter().GetValue(); got != 1 {
		t.Errorf("received = %v, want 1", got)
	}
}
