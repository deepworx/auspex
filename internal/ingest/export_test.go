package ingest

import alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"

// StreamAccessLogs lets tests drive the handler with a fake stream, which
// controls when a message arrives relative to the stream's end.
func (f *FrontEnd) StreamAccessLogs(stream alsv3.AccessLogService_StreamAccessLogsServer) error {
	return f.handler.StreamAccessLogs(stream)
}
