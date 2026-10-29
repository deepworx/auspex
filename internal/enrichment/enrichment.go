// Package enrichment turns the message stream of one Log Source into
// Enriched Access Logs: it maps every Access Log Entry, drops the invalid
// ones and runs the enrichers on the rest, tagging each with the Log Source
// identifier from the stream's first message.
package enrichment

import (
	"log/slog"
	"net/netip"

	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/ledger"
	"github.com/deepworx/auspex/internal/mapper"
	"github.com/deepworx/auspex/internal/row"
	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
)

// Enrichment opens Enrichment Streams. It is safe for concurrent use.
type Enrichment struct {
	cluster   string
	mapper    *mapper.Mapper
	enrichers []enrich.Enricher
	ledger    *ledger.Ledger
	logger    *slog.Logger
}

// New returns an Enrichment that tags rows with cluster, keeps dynamic
// metadata only from metadataNamespaces and runs enrichers in order. It
// records in entries every entry as received and those that can't be
// mapped as dropped invalid.
func New(cluster string, metadataNamespaces []string, enrichers []enrich.Enricher, entries *ledger.Ledger, logger *slog.Logger) *Enrichment {
	return &Enrichment{
		cluster: cluster, mapper: mapper.New(metadataNamespaces), enrichers: enrichers,
		ledger: entries, logger: logger,
	}
}

// Stream is the Enrichment Stream of one Log Source connected from peer. It
// is not safe for concurrent use.
type Stream struct {
	enrichment *Enrichment
	peer       netip.Addr
	source     mapper.Source
	enrichers  []enrich.StreamEnricher
	started    bool
}

// Open starts the Enrichment Stream of a Log Source connected from peer,
// which is invalid if unknown.
func (e *Enrichment) Open(peer netip.Addr) *Stream {
	return &Stream{enrichment: e, peer: peer}
}

// Enrich returns the Enriched Access Logs of msg's valid entries.
func (s *Stream) Enrich(msg *alsv3.StreamAccessLogsMessage) []*row.Row {
	if !s.started {
		s.start(msg.GetIdentifier())
	}
	m := s.enrichment.mapper
	var rows []*row.Row
	for _, entry := range msg.GetHttpLogs().GetLogEntry() {
		r, err := m.HTTP(s.source, entry)
		rows = s.appendEnriched(rows, r, err)
	}
	for _, entry := range msg.GetTcpLogs().GetLogEntry() {
		r, err := m.TCP(s.source, entry)
		rows = s.appendEnriched(rows, r, err)
	}
	return rows
}

// start caches the identifier, which Envoy sends only on the first message,
// and creates the per-stream enrichers.
func (s *Stream) start(id *alsv3.StreamAccessLogsMessage_Identifier) {
	s.started = true
	s.source = mapper.Source{
		Cluster:     s.enrichment.cluster,
		NodeID:      id.GetNode().GetId(),
		NodeCluster: id.GetNode().GetCluster(),
		LogName:     id.GetLogName(),
	}
	info := enrich.Stream{Peer: s.peer, NodeID: s.source.NodeID}
	for _, e := range s.enrichment.enrichers {
		s.enrichers = append(s.enrichers, e.ForStream(info))
	}
}

func (s *Stream) appendEnriched(rows []*row.Row, r row.Row, err error) []*row.Row {
	if !s.enrichment.account(err) {
		return rows
	}
	for _, e := range s.enrichers {
		e.Enrich(&r)
	}
	return append(rows, &r)
}

// account records a mapped entry as received and, if mapping failed, as
// dropped invalid. It reports whether the entry is kept.
func (e *Enrichment) account(mapErr error) bool {
	e.ledger.Receive(1)
	if mapErr != nil {
		e.logger.Debug("dropping invalid entry", "error", mapErr)
		e.ledger.Drop(ledger.Invalid, 1)
		return false
	}
	return true
}
