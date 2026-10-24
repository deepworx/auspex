// Package mapper turns ALS Access Log Entries into Enriched Access Log rows.
// It is pure: no I/O, no clock, no shared mutable state. Enrichment fills
// its own columns on the returned row afterwards.
//
// Each column group has its own file (address.go, http.go, tcp.go, ...), so
// field mappings can be added side by side.
package mapper

import (
	"fmt"
	"math"
	"time"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/deepworx/auspex/internal/row"
)

// Source describes where an entry came from: the configured cluster and the
// Log Source identifier cached from the stream's first message.
type Source struct {
	Cluster     string
	NodeID      string
	NodeCluster string
	LogName     string
}

// Mapper converts entries. It holds only read-only settings and is safe for
// concurrent use.
type Mapper struct {
	metadataNamespaces map[string]bool
}

// New returns a Mapper that keeps dynamic metadata only from the given filter
// namespaces.
func New(metadataNamespaces []string) *Mapper {
	m := &Mapper{metadataNamespaces: make(map[string]bool, len(metadataNamespaces))}
	for _, ns := range metadataNamespaces {
		m.metadataNamespaces[ns] = true
	}
	return m
}

// HTTP maps an HTTP Access Log Entry. An error means the entry can't be
// converted and must be dropped as invalid.
func (m *Mapper) HTTP(src Source, entry *datav3.HTTPAccessLogEntry) (row.Row, error) {
	r := row.New()
	r.EntryType = row.EntryTypeHTTP
	mapSource(&r, src)
	if err := m.mapCommon(&r, entry.GetCommonProperties()); err != nil {
		return row.Row{}, err
	}
	r.Protocol = httpProtocol(entry.GetProtocolVersion())
	mapHTTPRequest(&r, entry.GetRequest())
	mapHTTPResponse(&r, entry.GetResponse())
	return r, nil
}

func mapSource(r *row.Row, src Source) {
	r.Cluster = src.Cluster
	r.SourceNodeID = src.NodeID
	r.SourceNodeCluster = src.NodeCluster
	r.SourceLogName = src.LogName
}

func (m *Mapper) mapCommon(r *row.Row, c *datav3.AccessLogCommon) error {
	r.Timestamp = c.GetStartTime().AsTime().UTC()
	r.DurationMs = millis(c.GetDuration())
	r.UpstreamTTFBMs = millis(c.GetTimeToFirstUpstreamRxByte())
	if err := mapAddresses(r, c); err != nil {
		return err
	}
	mapOutcome(r, c)
	mapTLS(r, c.GetTlsProperties())
	mapRoute(r, c)
	r.DynamicMetadata = m.flattenMetadata(c.GetMetadata())
	return nil
}

func mapAddresses(r *row.Row, c *datav3.AccessLogCommon) error {
	if err := mapAddress(c.GetDownstreamRemoteAddress(), &r.ClientAddress, &r.ClientPort); err != nil {
		return fmt.Errorf("downstream_remote_address: %w", err)
	}
	if err := mapAddress(c.GetDownstreamDirectRemoteAddress(), &r.PeerAddress, &r.PeerPort); err != nil {
		return fmt.Errorf("downstream_direct_remote_address: %w", err)
	}
	if err := mapAddress(c.GetDownstreamLocalAddress(), &r.LocalAddress, &r.LocalPort); err != nil {
		return fmt.Errorf("downstream_local_address: %w", err)
	}
	if err := mapAddress(c.GetUpstreamRemoteAddress(), &r.UpstreamAddress, &r.UpstreamPort); err != nil {
		return fmt.Errorf("upstream_remote_address: %w", err)
	}
	return nil
}

// millis truncates to whole milliseconds, saturating at the column's range.
// A missing or negative duration is 0.
func millis(d *durationpb.Duration) uint32 {
	if d == nil {
		return 0
	}
	ms := d.AsDuration() / time.Millisecond
	return uint32(max(0, min(ms, math.MaxUint32)))
}
