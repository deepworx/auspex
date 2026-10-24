package mapper

import (
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"

	"github.com/deepworx/auspex/internal/row"
)

var httpProtocols = map[datav3.HTTPAccessLogEntry_HTTPVersion]string{
	datav3.HTTPAccessLogEntry_HTTP10: "HTTP/1.0",
	datav3.HTTPAccessLogEntry_HTTP11: "HTTP/1.1",
	datav3.HTTPAccessLogEntry_HTTP2:  "HTTP/2",
	datav3.HTTPAccessLogEntry_HTTP3:  "HTTP/3",
}

func httpProtocol(v datav3.HTTPAccessLogEntry_HTTPVersion) string {
	return httpProtocols[v]
}

func mapHTTPRequest(r *row.Row, req *datav3.HTTPRequestProperties) {
	if m := req.GetRequestMethod(); m != corev3.RequestMethod_METHOD_UNSPECIFIED {
		r.Method = m.String()
	}
	r.Scheme = req.GetScheme()
	r.Authority = req.GetAuthority()
	r.Path, r.Query, _ = strings.Cut(req.GetPath(), "?")
	r.UserAgent = req.GetUserAgent()
	r.Referer = req.GetReferer()
	r.ForwardedFor = req.GetForwardedFor()
	r.RequestID = req.GetRequestId()
	r.RequestHeaders = req.GetRequestHeaders()
	r.BytesReceived = req.GetRequestHeadersBytes() + req.GetRequestBodyBytes()
}

func mapHTTPResponse(r *row.Row, resp *datav3.HTTPResponseProperties) {
	r.ResponseCode = uint16(resp.GetResponseCode().GetValue())
	r.ResponseCodeDetails = resp.GetResponseCodeDetails()
	r.ResponseHeaders = resp.GetResponseHeaders()
	r.BytesSent = resp.GetResponseHeadersBytes() + resp.GetResponseBodyBytes()
}
