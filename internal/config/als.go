package config

import "errors"

// ALS configures the Access Log Service gRPC listener.
type ALS struct {
	ListenAddress string `yaml:"listen_address"`
	// TLS switches the listener to server-only TLS. Without it the listener
	// is plaintext.
	TLS ALSTLS `yaml:"tls"`
}

// ALSTLS points at the PEM certificate and key served on the ALS listener.
// Both files are hot-reloaded when they change.
type ALSTLS struct {
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

// Enabled reports whether TLS is configured.
func (t ALSTLS) Enabled() bool { return t.CertFile != "" || t.KeyFile != "" }

func defaultALS() ALS {
	return ALS{ListenAddress: ":8080"}
}

func (a ALS) validate() []error {
	var errs []error
	if a.ListenAddress == "" {
		errs = append(errs, errors.New("als.listen_address must not be empty"))
	}
	if a.TLS.Enabled() && (a.TLS.CertFile == "" || a.TLS.KeyFile == "") {
		errs = append(errs, errors.New("als.tls.cert_file and als.tls.key_file must be set together"))
	}
	return errs
}
