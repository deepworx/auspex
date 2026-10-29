package service_test

import (
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/client-go/kubernetes/fake"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/service"
)

const (
	drainBudget  = 10 * time.Second
	awaitTimeout = 5 * time.Second
)

// hungWarehouse accepts every request and answers none, so a write stays in
// flight until the client gives up. requests reports each request's context,
// which ends when the client cancels.
type hungWarehouse struct {
	server   *httptest.Server
	caFile   string
	requests chan context.Context
}

func startHungWarehouse(t *testing.T) *hungWarehouse {
	t.Helper()
	w := &hungWarehouse{requests: make(chan context.Context, 16)}
	testDone := make(chan struct{})
	w.server = httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The server notices a cancelled request only once the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		w.requests <- r.Context()
		select {
		case <-r.Context().Done():
		case <-testDone:
		}
	}))
	t.Cleanup(w.server.Close)
	t.Cleanup(func() { close(testDone) })

	w.caFile = filepath.Join(t.TempDir(), "ca.pem")
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: w.server.Certificate().Raw})
	if err := os.WriteFile(w.caFile, ca, 0o600); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestShutdownDrainsWithinBudgetThenClosesAdminPort(t *testing.T) {
	warehouse := startHungWarehouse(t)
	shutdownClock := clocktesting.NewFakeClock(time.Now())

	cfg := config.Default()
	cfg.Cluster = "test"
	cfg.ClickHouse.URL = warehouse.server.URL
	cfg.ClickHouse.CAFile = warehouse.caFile
	cfg.ALS.ListenAddress = "127.0.0.1:0"
	cfg.Admin.ListenAddress = "127.0.0.1:0"
	cfg.Pipeline.Inserters = 1
	cfg.Pipeline.FlushRows = 1
	cfg.Pipeline.FlushInterval = 24 * time.Hour
	cfg.Pipeline.DrainBudget = drainBudget
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(cfg, service.Options{
		Clock:         clocktesting.NewFakeClock(time.Now()),
		ShutdownClock: shutdownClock,
		Kubernetes:    fake.NewClientset(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	await(t, "/readyz = 200", func() bool { return readyz(t, svc) == http.StatusOK })

	stream := openStream(t, svc)
	if err := stream.Send(&alsv3.StreamAccessLogsMessage{
		Identifier: &alsv3.StreamAccessLogsMessage_Identifier{Node: &corev3.Node{Id: "gw"}},
		LogEntries: &alsv3.StreamAccessLogsMessage_HttpLogs{HttpLogs: &alsv3.StreamAccessLogsMessage_HTTPAccessLogEntries{
			LogEntry: []*datav3.HTTPAccessLogEntry{{
				CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.Now()},
				Request:          &datav3.HTTPRequestProperties{Path: "/"},
			}},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	var write context.Context
	select {
	case write = <-warehouse.requests:
	case <-time.After(awaitTimeout):
		t.Fatal("the entry's write never reached the warehouse")
	}

	cancel()

	await(t, "stream closed by shutdown", func() bool {
		return metric(t, svc, "auspex_stream_closes_total", "shutdown") == 1
	})
	if _, err := stream.CloseAndRecv(); err != nil {
		t.Errorf("stream ended with %v, want OK", err)
	}
	if code := readyz(t, svc); code != http.StatusServiceUnavailable {
		t.Errorf("/readyz during the drain = %d, want 503", code)
	}

	shutdownClock.Step(drainBudget - time.Millisecond)
	select {
	case <-write.Done():
		t.Fatal("the write was cancelled within the Drain Budget")
	case err := <-done:
		t.Fatalf("Run returned within the Drain Budget: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	shutdownClock.Step(time.Millisecond)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run() = %v", err)
		}
	case <-time.After(awaitTimeout):
		t.Fatal("Run did not return after the Drain Budget")
	}
	if got := metric(t, svc, "auspex_entries_dropped_total", "shutdown"); got != 1 {
		t.Errorf("entries dropped as shutdown = %v, want 1", got)
	}
	if conn, err := net.Dial("tcp", svc.AdminAddr().String()); err == nil {
		_ = conn.Close()
		t.Error("admin port still accepts connections after Run returned")
	}
}

func openStream(t *testing.T, svc *service.Service) alsv3.AccessLogService_StreamAccessLogsClient {
	t.Helper()
	conn, err := grpc.NewClient(svc.ALSAddr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	stream, err := alsv3.NewAccessLogServiceClient(conn).StreamAccessLogs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func readyz(t *testing.T, svc *service.Service) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+svc.AdminAddr().String()+"/readyz", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// metric returns the counter name's series with the given reason label.
func metric(t *testing.T, svc *service.Service, name, reason string) float64 {
	t.Helper()
	families, err := svc.Gatherer().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, m := range family.GetMetric() {
			for _, label := range m.GetLabel() {
				if label.GetName() == "reason" && label.GetValue() == reason {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	t.Fatalf("no series %s{reason=%q}", name, reason)
	return 0
}

func await(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(awaitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", awaitTimeout, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
