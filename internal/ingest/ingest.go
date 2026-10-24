// Package ingest serves Envoy's AccessLogService.StreamAccessLogs. Each
// stream is handled on its own goroutine, which receives, maps and enriches
// entries inline and enqueues them without ever blocking Envoy.
package ingest

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/peer"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/mapper"
	"github.com/deepworx/auspex/internal/metrics"
	"github.com/deepworx/auspex/internal/row"
)

// Queue accepts rows without blocking.
type Queue interface {
	Enqueue(*row.Row)
}

// Server implements the ALS gRPC service.
type Server struct {
	alsv3.UnimplementedAccessLogServiceServer

	cluster   string
	mapper    *mapper.Mapper
	queue     Queue
	enrichers []enrich.Enricher
	received  prometheus.Counter
	dropped   *metrics.Dropped
	logger    *slog.Logger

	clock        clock.Clock
	maxAge       time.Duration
	streams      *streamMetrics
	closing      chan struct{}
	closeStreams sync.Once
}

// New returns an ALS server that tags rows with cluster and hands them to
// queue after running enrichers in order. Entries the mapper rejects are
// counted as invalid drops. Every entry counts as received. Each stream ends
// with OK after maxAge ±20% on clk.
func New(cluster string, m *mapper.Mapper, queue Queue, enrichers []enrich.Enricher, received prometheus.Counter, dropped *metrics.Dropped, clk clock.Clock, maxAge time.Duration, logger *slog.Logger, reg prometheus.Registerer) *Server {
	return &Server{
		cluster: cluster, mapper: m, queue: queue, enrichers: enrichers, received: received, dropped: dropped, logger: logger,
		clock: clk, maxAge: maxAge, streams: newStreamMetrics(reg), closing: make(chan struct{}),
	}
}

// CloseStreams ends every open stream with OK, and every later one right
// away.
func (s *Server) CloseStreams() {
	s.closeStreams.Do(func() { close(s.closing) })
}

// StreamAccessLogs receives until the Log Source closes the stream, the stream
// reaches its max age or the server closes streams.
func (s *Server) StreamAccessLogs(stream alsv3.AccessLogService_StreamAccessLogsServer) error {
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
func (s *Server) serve(stream alsv3.AccessLogService_StreamAccessLogsServer, expired <-chan time.Time) (string, error) {
	st := &streamState{server: s, peer: peerAddr(stream)}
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
	server    *Server
	peer      netip.Addr
	source    mapper.Source
	enrichers []enrich.StreamEnricher
	started   bool
}

func (st *streamState) handle(msg *alsv3.StreamAccessLogsMessage) {
	if !st.started {
		st.start(msg.GetIdentifier())
	}
	m := st.server.mapper
	for _, entry := range msg.GetHttpLogs().GetLogEntry() {
		st.enqueue(m.HTTP(st.source, entry))
	}
	for _, entry := range msg.GetTcpLogs().GetLogEntry() {
		st.enqueue(m.TCP(st.source, entry))
	}
}

// start caches the identifier, which Envoy sends only on the first message.
func (st *streamState) start(id *alsv3.StreamAccessLogsMessage_Identifier) {
	st.started = true
	st.source = mapper.Source{
		Cluster:     st.server.cluster,
		NodeID:      id.GetNode().GetId(),
		NodeCluster: id.GetNode().GetCluster(),
		LogName:     id.GetLogName(),
	}
	info := enrich.Stream{Peer: st.peer, NodeID: st.source.NodeID}
	for _, e := range st.server.enrichers {
		st.enrichers = append(st.enrichers, e.ForStream(info))
	}
}

func (st *streamState) enqueue(r row.Row, err error) {
	st.server.received.Inc()
	if err != nil {
		st.server.logger.Debug("dropping invalid entry", "error", err)
		st.server.dropped.Add(metrics.DropInvalid, 1)
		return
	}
	for _, e := range st.enrichers {
		e.Enrich(&r)
	}
	st.server.queue.Enqueue(&r)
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
