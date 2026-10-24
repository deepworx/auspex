package mapper

import (
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"

	"github.com/deepworx/auspex/internal/row"
)

func mapHTTPRequest(r *row.Row, req *datav3.HTTPRequestProperties) {
	if m := req.GetRequestMethod(); m != corev3.RequestMethod_METHOD_UNSPECIFIED {
		r.Method = m.String()
	}
	r.Authority = req.GetAuthority()
	r.Path = req.GetPath()
}

func mapHTTPResponse(r *row.Row, resp *datav3.HTTPResponseProperties) {
	r.ResponseCode = uint16(resp.GetResponseCode().GetValue())
}
