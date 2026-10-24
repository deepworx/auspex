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

	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/peer"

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
}

// New returns an ALS server that tags rows with cluster and hands them to
// queue after running enrichers in order. Entries the mapper rejects are
// counted as invalid drops. Every entry counts as received.
func New(cluster string, m *mapper.Mapper, queue Queue, enrichers []enrich.Enricher, received prometheus.Counter, dropped *metrics.Dropped, logger *slog.Logger) *Server {
	return &Server{cluster: cluster, mapper: m, queue: queue, enrichers: enrichers, received: received, dropped: dropped, logger: logger}
}

// StreamAccessLogs receives until the client closes the stream.
func (s *Server) StreamAccessLogs(stream alsv3.AccessLogService_StreamAccessLogsServer) error {
	st := &streamState{server: s, peer: peerAddr(stream)}
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return stream.SendAndClose(&alsv3.StreamAccessLogsResponse{})
		}
		if err != nil {
			return err
		}
		st.handle(msg)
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
