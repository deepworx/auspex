package config

import (
	"errors"
	"fmt"
	"net/url"
	"time"
)

// GeoIP selects where the GeoIP2-schema MMDBs (GeoLite, GeoIP or DB-IP) come
// from: operator-supplied files or an S3-compatible bucket, never both.
// Either path may be empty or not exist yet; files are picked up and
// hot-reloaded as they appear and change.
type GeoIP struct {
	CityDatabase string  `yaml:"city_database"`
	ASNDatabase  string  `yaml:"asn_database"`
	S3           GeoIPS3 `yaml:"s3"`
}

// GeoIPS3 points at MMDB objects in an S3-compatible bucket. They are held
// in memory only. Objects are addressed path-style, as endpoint/bucket/key.
type GeoIPS3 struct {
	// Endpoint is the base URL of the S3 API. Requests are signed, so the
	// secret never leaves the pod, but only https protects the objects.
	Endpoint string `yaml:"endpoint"`
	Region   string `yaml:"region"`
	Bucket   string `yaml:"bucket"`
	// CityKey and ASNKey name the objects; one of them may be empty.
	CityKey string `yaml:"city_key"`
	ASNKey  string `yaml:"asn_key"`
	// AccessKeyIDFile and SecretAccessKeyFile hold the credentials; secrets
	// are only ever passed as files.
	AccessKeyIDFile     string `yaml:"access_key_id_file"`
	SecretAccessKeyFile string `yaml:"secret_access_key_file"`
	// PollInterval is how often the objects are checked for a new version.
	PollInterval time.Duration `yaml:"poll_interval"`
	// RequestTimeout bounds each request, including the download.
	RequestTimeout time.Duration `yaml:"request_timeout"`
}

func defaultGeoIP() GeoIP {
	return GeoIP{S3: defaultGeoIPS3()}
}

func defaultGeoIPS3() GeoIPS3 {
	return GeoIPS3{PollInterval: time.Hour, RequestTimeout: 5 * time.Minute}
}

// Enabled reports whether a bucket, object or credential is set. Durations
// alone don't turn the source on.
func (s GeoIPS3) Enabled() bool {
	s.PollInterval, s.RequestTimeout = 0, 0
	return s != GeoIPS3{}
}

func (g GeoIP) validate() []error {
	if g.S3 == defaultGeoIPS3() {
		return nil
	}
	errs := g.S3.validate()
	if g.CityDatabase != "" || g.ASNDatabase != "" {
		errs = append(errs, errors.New("geoip.s3 must not be combined with geoip.city_database or geoip.asn_database"))
	}
	return errs
}

func (s GeoIPS3) validate() []error {
	var errs []error
	if s.Endpoint == "" {
		errs = append(errs, errors.New("geoip.s3.endpoint is required"))
	} else if u, err := url.Parse(s.Endpoint); err != nil {
		errs = append(errs, fmt.Errorf("geoip.s3.endpoint: %w", err))
	} else if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		errs = append(errs, fmt.Errorf("geoip.s3.endpoint must be an http or https URL, got %q", s.Endpoint))
	}
	if s.Region == "" {
		errs = append(errs, errors.New("geoip.s3.region is required"))
	}
	if s.Bucket == "" {
		errs = append(errs, errors.New("geoip.s3.bucket is required"))
	}
	if s.CityKey == "" && s.ASNKey == "" {
		errs = append(errs, errors.New("geoip.s3 needs city_key or asn_key"))
	}
	if s.AccessKeyIDFile == "" {
		errs = append(errs, errors.New("geoip.s3.access_key_id_file is required"))
	}
	if s.SecretAccessKeyFile == "" {
		errs = append(errs, errors.New("geoip.s3.secret_access_key_file is required"))
	}
	if s.PollInterval <= 0 {
		errs = append(errs, errors.New("geoip.s3.poll_interval must be positive"))
	}
	if s.RequestTimeout <= 0 {
		errs = append(errs, errors.New("geoip.s3.request_timeout must be positive"))
	}
	return errs
}
