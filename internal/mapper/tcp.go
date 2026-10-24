package mapper

import (
	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"

	"github.com/deepworx/auspex/internal/row"
)

// ProtocolTCP is the protocol column value of TCP entries.
const ProtocolTCP = "tcp"

// TCP maps a TCP Access Log Entry. An error means the entry can't be
// converted and must be dropped as invalid.
func (m *Mapper) TCP(src Source, entry *datav3.TCPAccessLogEntry) (row.Row, error) {
	r := row.New()
	r.EntryType = row.EntryTypeTCP
	mapSource(&r, src)
	if err := m.mapCommon(&r, entry.GetCommonProperties()); err != nil {
		return row.Row{}, err
	}
	r.Protocol = ProtocolTCP
	conn := entry.GetConnectionProperties()
	r.BytesReceived = conn.GetReceivedBytes()
	r.BytesSent = conn.GetSentBytes()
	return r, nil
}
