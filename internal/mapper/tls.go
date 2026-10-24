package mapper

import (
	"crypto/tls"
	"math"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"

	"github.com/deepworx/auspex/internal/row"
)

// tlsVersions uses Envoy's own spelling (%DOWNSTREAM_TLS_VERSION%).
var tlsVersions = map[datav3.TLSProperties_TLSVersion]string{
	datav3.TLSProperties_TLSv1:   "TLSv1",
	datav3.TLSProperties_TLSv1_1: "TLSv1.1",
	datav3.TLSProperties_TLSv1_2: "TLSv1.2",
	datav3.TLSProperties_TLSv1_3: "TLSv1.3",
}

func mapTLS(r *row.Row, t *datav3.TLSProperties) {
	if t == nil {
		return
	}
	r.TLSVersion = tlsVersions[t.GetTlsVersion()]
	if suite := t.GetTlsCipherSuite(); suite != nil && suite.GetValue() <= math.MaxUint16 {
		r.TLSCipher = tls.CipherSuiteName(uint16(suite.GetValue()))
	}
	r.TLSSNI = t.GetTlsSniHostname()
	r.TLSJA3 = t.GetJa3Fingerprint()

	peer := t.GetPeerCertificateProperties()
	r.TLSPeerSubject = peer.GetSubject()
	r.TLSPeerIssuer = peer.GetIssuer()
	for _, san := range peer.GetSubjectAltName() {
		if uri := san.GetUri(); uri != "" {
			r.TLSPeerURISANs = append(r.TLSPeerURISANs, uri)
		}
	}
}
