package mapper

import (
	"strings"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"

	"github.com/deepworx/auspex/internal/row"
)

func mapRoute(r *row.Row, c *datav3.AccessLogCommon) {
	r.RouteName = c.GetRouteName()
	r.UpstreamCluster = c.GetUpstreamCluster()
	r.RouteKind, r.RouteNamespace, r.RouteNameShort = parseRouteName(r.RouteName)
}

// parseRouteName splits an Envoy Gateway route name
// `<kind>/<ns>/<name>/rule/...` into its parts. Any other name yields empty
// parts.
func parseRouteName(name string) (kind, namespace, short string) {
	parts := strings.SplitN(name, "/", 5)
	if len(parts) < 4 || parts[3] != "rule" || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", ""
	}
	return parts[0], parts[1], parts[2]
}
