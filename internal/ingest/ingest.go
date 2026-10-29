// Package ingest is the ALS Front-End: it serves Envoy's
// AccessLogService.StreamAccessLogs. Each stream is handled on its own
// goroutine, which receives messages, enriches their entries inline and
// enqueues them without ever blocking Envoy.
package ingest

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/peer"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/enrichment"
	"github.com/deepworx/auspex/internal/row"
)

// Queue accepts rows without blocking.
type Queue interface {
	Enqueue(*row.Row)
}

// server implements the ALS gRPC service.
type server struct {
	alsv3.UnimplementedAccessLogServiceServer

	enrichment *enrichment.Enrichment
	queue      Queue

	clock     clock.Clock
	maxAge    time.Duration
	streams   *streamMetrics
	closing   chan struct{}
	closeOnce sync.Once
}

// newServer returns an ALS server that runs each stream through e and hands
// the Enriched Access Logs to queue. Each stream ends with OK after maxAge
// ±20% on clk.
func newServer(e *enrichment.Enrichment, queue Queue, clk clock.Clock, maxAge time.Duration, reg prometheus.Registerer) *server {
	return &server{
		enrichment: e, queue: queue,
		clock: clk, maxAge: maxAge, streams: newStreamMetrics(reg), closing: make(chan struct{}),
	}
}

// closeStreams ends every open stream with OK, and every later one right
// away.
func (s *server) closeStreams() {
	s.closeOnce.Do(func() { close(s.closing) })
}

// StreamAccessLogs receives until the Log Source closes the stream, the stream
// reaches its max age or the server closes streams.
func (s *server) StreamAccessLogs(stream alsv3.AccessLogService_StreamAccessLogsServer) error {
	age := s.clock.NewTimer(jitteredAge(s.maxAge))
	defer age.Stop()
	s.streams.open.Inc()
	reason, err := s.serve(stream, age.C())
	s.streams.open.Dec()
	s.streams.closes.WithLabelValues(reason).Inc()
	if err != nil {
		return err
	}
	return stream.SendAndClose(&alsv3.StreamAccessLogsResponse{})
}

// serve handles messages until the stream should end and returns why.
// Messages Recv returns after that are handled by receive; only those still
// in transit when the handler returns are lost.
func (s *server) serve(stream alsv3.AccessLogService_StreamAccessLogsServer, expired <-chan time.Time) (string, error) {
	st := &streamState{stream: s.enrichment.Open(peerAddr(stream)), queue: s.queue}
	msgs := make(chan *alsv3.StreamAccessLogsMessage)
	recvErr := make(chan error, 1)
	stopped := make(chan struct{})
	defer close(stopped)
	go receive(stream, st, msgs, recvErr, stopped)
	for {
		select {
		case msg := <-msgs:
			st.handle(msg)
		case err := <-recvErr:
			if errors.Is(err, io.EOF) {
				return CloseLogSource, nil
			}
			return CloseError, err
		case <-expired:
			return CloseMaxAge, nil
		case <-s.closing:
			return CloseShutdown, nil
		}
	}
}

// receive forwards messages to serve until Recv fails, which it does at
// the latest once the handler has returned. Once serve has stopped, it
// handles the messages itself, so none that Recv returned goes uncounted.
func receive(stream alsv3.AccessLogService_StreamAccessLogsServer, st *streamState, msgs chan<- *alsv3.StreamAccessLogsMessage, errs chan<- error, stopped <-chan struct{}) {
	for {
		msg, err := stream.Recv()
		if err != nil {
			errs <- err
			return
		}
		select {
		case msgs <- msg:
		case <-stopped:
			st.handle(msg)
		}
	}
}

type streamState struct {
	stream *enrichment.Stream
	queue  Queue
}

func (st *streamState) handle(msg *alsv3.StreamAccessLogsMessage) {
	for _, r := range st.stream.Enrich(msg) {
		st.queue.Enqueue(r)
	}
}

func peerAddr(stream alsv3.AccessLogService_StreamAccessLogsServer) netip.Addr {
	p, ok := peer.FromContext(stream.Context())
	if !ok {
		return netip.Addr{}
	}
	if tcp, ok := p.Addr.(*net.TCPAddr); ok {
		addr, _ := netip.AddrFromSlice(tcp.IP)
		return addr.Unmap()
	}
	return netip.Addr{}
}
