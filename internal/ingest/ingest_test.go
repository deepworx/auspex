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
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/timestamppb"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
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

// stuckQueue never returns from Enqueue until released, so the handler
// calling it never returns either.
type stuckQueue struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (q *stuckQueue) Enqueue(*row.Row) {
	q.once.Do(func() { close(q.entered) })
	<-q.release
}

type frontEnd struct {
	*ingest.FrontEnd
	clock    *clocktesting.FakeClock
	registry *prometheus.Registry
	received prometheus.Counter
	served   chan error
}

// serve starts a plaintext front-end on loopback with a 5m max stream age.
func serve(t *testing.T, q ingest.Queue) *frontEnd {
	t.Helper()
	reg := prometheus.NewRegistry()
	received := metrics.NewReceived(reg)
	logger := slog.New(slog.DiscardHandler)
	enriching := enrichment.New("test", nil, nil, received, metrics.NewDropped(reg), logger)
	clk := clocktesting.NewFakeClock(time.Now())
	cfg := config.ALS{ListenAddress: "127.0.0.1:0", MaxStreamAge: 5 * time.Minute}
	f, err := ingest.Listen(cfg, enriching, q, clk, reg, logger)
	if err != nil {
		t.Fatal(err)
	}
	fe := &frontEnd{FrontEnd: f, clock: clk, registry: reg, received: received, served: make(chan error, 1)}
	go func() { fe.served <- f.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		f.Stop(ctx)
	})
	return fe
}

func (f *frontEnd) open(t *testing.T) alsv3.AccessLogService_StreamAccessLogsClient {
	t.Helper()
	conn, err := grpc.NewClient(f.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	stream, err := alsv3.NewAccessLogServiceClient(conn).StreamAccessLogs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(httpMessage()); err != nil {
		t.Fatal(err)
	}
	return stream
}

func httpMessage() *alsv3.StreamAccessLogsMessage {
	return &alsv3.StreamAccessLogsMessage{
		Identifier: &alsv3.StreamAccessLogsMessage_Identifier{LogName: "als"},
		LogEntries: &alsv3.StreamAccessLogsMessage_HttpLogs{HttpLogs: &alsv3.StreamAccessLogsMessage_HTTPAccessLogEntries{
			LogEntry: []*datav3.HTTPAccessLogEntry{{CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.Now()}}},
		}},
	}
}

func TestStopEndsStreamsWithOK(t *testing.T) {
	q := &queue{}
	f := serve(t, q)
	stream := f.open(t)
	await(t, "entry enqueued", func() bool { return q.len() == 1 })

	f.Stop(t.Context())

	if _, err := stream.CloseAndRecv(); err != nil {
		t.Fatalf("stream ended with %v, want OK", err)
	}
	if err := <-f.served; err != nil {
		t.Errorf("Serve = %v, want nil", err)
	}
	assertMetric(t, f.registry, 1, "auspex_stream_closes_total", "shutdown")
	assertMetric(t, f.registry, 0, "auspex_streams_open", "")
}

func TestStopCutsOffAHandlerThatDoesNotReturnOnceCtxEnds(t *testing.T) {
	q := &stuckQueue{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(q.release) })
	f := serve(t, q)
	stream := f.open(t)
	<-q.entered

	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		f.Stop(ctx)
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("Stop returned before ctx ended while a handler was running")
	case <-time.After(100 * time.Millisecond):
	}

	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return once ctx ended")
	}
	if _, err := stream.CloseAndRecv(); err == nil {
		t.Error("cut-off stream ended with OK, want an error")
	}
}

func TestStreamEndsWithOKAfterJitteredMaxAge(t *testing.T) {
	q := &queue{}
	f := serve(t, q)
	stream := f.open(t)
	await(t, "entry enqueued", func() bool { return q.len() == 1 })

	// 5m ±20% lets the stream survive 3m50s.
	f.clock.Step(3*time.Minute + 50*time.Second)
	time.Sleep(100 * time.Millisecond)
	assertMetric(t, f.registry, 1, "auspex_streams_open", "")
	assertMetric(t, f.registry, 0, "auspex_stream_closes_total", "max_age")

	f.clock.Step(2*time.Minute + 20*time.Second)
	if _, err := stream.CloseAndRecv(); err != nil {
		t.Fatalf("stream ended with %v, want OK", err)
	}
	await(t, "max_age close", func() bool { return value(t, f.registry, "auspex_stream_closes_total", "max_age") == 1 })
	assertMetric(t, f.registry, 0, "auspex_streams_open", "")
}

func TestLogSourceClosingItsStreamCountsAsLogSourceClose(t *testing.T) {
	q := &queue{}
	f := serve(t, q)
	stream := f.open(t)

	if _, err := stream.CloseAndRecv(); err != nil {
		t.Fatalf("stream ended with %v, want OK", err)
	}

	await(t, "log_source close", func() bool { return value(t, f.registry, "auspex_stream_closes_total", "log_source") == 1 })
	if got := q.len(); got != 1 {
		t.Errorf("enqueued %d entries, want 1", got)
	}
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
	q := &queue{}
	f := serve(t, q)
	ctx, endRPC := context.WithCancel(t.Context())
	stream := &heldStream{ctx: ctx, release: make(chan struct{}), msg: httpMessage()}

	f.Stop(t.Context())
	if err := f.StreamAccessLogs(stream); err != nil {
		t.Fatalf("StreamAccessLogs = %v, want nil", err)
	}
	endRPC()
	close(stream.release)

	await(t, "message returned by Recv after the stream closed enqueued", func() bool { return q.len() == 1 })
	var m dto.Metric
	if err := f.received.Write(&m); err != nil {
		t.Fatal(err)
	}
	if got := m.GetCounter().GetValue(); got != 1 {
		t.Errorf("received = %v, want 1", got)
	}
}

func await(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out awaiting %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertMetric(t *testing.T, reg prometheus.Gatherer, want float64, name, reason string) {
	t.Helper()
	if got := value(t, reg, name, reason); got != want {
		t.Errorf("%s{reason=%q} = %v, want %v", name, reason, got, want)
	}
}

// value reads a counter or gauge, selecting the series by its reason label
// when reason is set.
func value(t *testing.T, reg prometheus.Gatherer, name, reason string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, m := range family.GetMetric() {
			if reason != "" && !hasReason(m.GetLabel(), reason) {
				continue
			}
			if c := m.GetCounter(); c != nil {
				return c.GetValue()
			}
			return m.GetGauge().GetValue()
		}
	}
	t.Fatalf("metric %s not found", name)
	return 0
}

func hasReason(labels []*dto.LabelPair, reason string) bool {
	for _, l := range labels {
		if l.GetName() == "reason" && l.GetValue() == reason {
			return true
		}
	}
	return false
}
