// Package enrich defines how enrichers (Geo/ASN, Kubernetes) plug into
// the Enrichment Stream. Each enricher lives in its own package and fills only its own
// columns on a mapped row.
package enrich

import (
	"net/netip"

	"github.com/deepworx/auspex/internal/row"
)

// Stream describes one ALS stream to an enricher.
type Stream struct {
	// Peer is the gRPC peer IP of the stream, i.e. the Gateway Workload.
	Peer netip.Addr
	// NodeID is the Log Source identifier's node.id.
	NodeID string
}

// Enricher hands out per-stream enrichers, so work that depends only on the
// stream (such as resolving the Gateway Workload) happens once per stream.
type Enricher interface {
	ForStream(Stream) StreamEnricher
}

// StreamEnricher enriches rows of one stream. Enrich runs on the stream's
// goroutine and must never block.
type StreamEnricher interface {
	Enrich(*row.Row)
}
