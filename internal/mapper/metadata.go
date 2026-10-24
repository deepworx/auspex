package mapper

import (
	"encoding/json"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"google.golang.org/protobuf/types/known/structpb"
)

// flattenMetadata keeps the allowlisted filter namespaces of the dynamic
// metadata as `<filter>.<key>`. String values are stored as is, any other
// value as JSON.
func (m *Mapper) flattenMetadata(md *corev3.Metadata) map[string]string {
	var out map[string]string
	for filter, fields := range md.GetFilterMetadata() {
		if !m.metadataNamespaces[filter] {
			continue
		}
		for key, value := range fields.GetFields() {
			if out == nil {
				out = make(map[string]string)
			}
			out[filter+"."+key] = metadataValue(value)
		}
	}
	return out
}

func metadataValue(v *structpb.Value) string {
	if s, ok := v.GetKind().(*structpb.Value_StringValue); ok {
		return s.StringValue
	}
	b, err := json.Marshal(v.AsInterface())
	if err != nil {
		return ""
	}
	return string(b)
}
