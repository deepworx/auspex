package config

// GeoIP points at operator-supplied GeoIP2-schema MMDBs (GeoLite, GeoIP or
// DB-IP). Either path may be empty or not exist yet; files are picked up and
// hot-reloaded as they appear and change.
type GeoIP struct {
	CityDatabase string `yaml:"city_database"`
	ASNDatabase  string `yaml:"asn_database"`
}

func defaultGeoIP() GeoIP {
	return GeoIP{}
}

func (GeoIP) validate() []error {
	return nil
}
