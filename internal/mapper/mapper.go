// Package mapper turns ALS Access Log Entries into Enriched Access Log rows.
// It is pure: no I/O, no clock, no shared state. Enrichment fills its own
// columns on the returned row afterwards.
//
// Each column group has its own file (address.go, http.go, ...), so field
// mappings can be added side by side.
package mapper

import (
	"fmt"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"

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

// HTTP maps an HTTP Access Log Entry. An error means the entry can't be
// converted and must be dropped as invalid.
func HTTP(src Source, entry *datav3.HTTPAccessLogEntry) (row.Row, error) {
	r := row.New()
	r.EntryType = row.EntryTypeHTTP
	mapSource(&r, src)
	if err := mapCommon(&r, entry.GetCommonProperties()); err != nil {
		return row.Row{}, err
	}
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

func mapCommon(r *row.Row, c *datav3.AccessLogCommon) error {
	r.Timestamp = c.GetStartTime().AsTime().UTC()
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
