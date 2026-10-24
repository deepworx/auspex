package e2e

import (
	"bytes"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"github.com/oschwald/maxminddb-golang/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

const (
	cityTestDB    = "GeoIP2-City-Test.mmdb"
	countryTestDB = "GeoIP2-Country-Test.mmdb"
	asnTestDB     = "GeoLite2-ASN-Test.mmdb"

	// testDBBuildEpoch is the build_epoch in the metadata of every test MMDB.
	testDBBuildEpoch = 1792695177
)

// withGeoIP points the City and ASN paths into the harness dir and installs
// the named test MMDBs there; an empty name leaves that file missing.
func withGeoIP(city, asn string) harness.Option {
	return harness.WithConfig(func(cfg *config.Config, dir string) {
		cfg.GeoIP.CityDatabase = filepath.Join(dir, "city.mmdb")
		cfg.GeoIP.ASNDatabase = filepath.Join(dir, "asn.mmdb")
		if city != "" {
			mustInstallMMDB(cfg.GeoIP.CityDatabase, city)
		}
		if asn != "" {
			mustInstallMMDB(cfg.GeoIP.ASNDatabase, asn)
		}
	})
}

// installMMDB replaces dst with the named test MMDB by rename, the way
// geoipupdate does.
func installMMDB(t *testing.T, dst, name string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "geoip", name))
	if err != nil {
		t.Fatal(err)
	}
	writeFileAtomic(t, dst, data)
}

func mustInstallMMDB(dst, name string) {
	data, err := os.ReadFile(filepath.Join("testdata", "geoip", name))
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		panic(err)
	}
}

func writeFileAtomic(t *testing.T, dst string, data []byte) {
	t.Helper()
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		t.Fatal(err)
	}
}

func sendFromClient(t *testing.T, s *harness.Stream, clientIP string) {
	t.Helper()
	s.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{
			StartTime:               timestamppb.New(harness.Epoch),
			DownstreamRemoteAddress: harness.SocketAddress(clientIP, 40000),
		},
	})
}

type geo struct {
	country, subdivision, city string
	latitude, longitude        float64
	accuracyRadius             uint16
	asn                        uint32
	asOrg                      string
}

func queryGeo(t *testing.T, h *harness.Harness, clientIP string) geo {
	t.Helper()
	var g geo
	h.ClickHouse.QueryRow(t, `
		SELECT client_country, client_subdivision, client_city,
		       round(toFloat64(client_latitude), 4), round(toFloat64(client_longitude), 4),
		       client_accuracy_radius, client_asn, client_as_org
		FROM auspex.access_logs
		WHERE cluster = ? AND client_address = toIPv6(?)`, []any{h.Cluster, clientIP},
		&g.country, &g.subdivision, &g.city, &g.latitude, &g.longitude,
		&g.accuracyRadius, &g.asn, &g.asOrg)
	return g
}

func awaitRowFrom(t *testing.T, h *harness.Harness, clientIP string) {
	t.Helper()
	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ? AND client_address = toIPv6(?)", h.Cluster, clientIP)
}

var linkoping = geo{
	country:        "SE",
	subdivision:    "Östergötland County",
	city:           "Linköping",
	latitude:       58.4167,
	longitude:      15.6167,
	accuracyRadius: 76,
	asn:            29518,
	asOrg:          "Bredband2 AB",
}

func TestPublicClientAddressGetsGeoAndASN(t *testing.T) {
	t.Parallel()
	h := harness.New(t, withGeoIP(cityTestDB, asnTestDB))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	sendFromClient(t, stream, "89.160.20.130")

	awaitRowFrom(t, h, "89.160.20.130")
	if got := queryGeo(t, h, "89.160.20.130"); got != linkoping {
		t.Errorf("geo = %+v, want %+v", got, linkoping)
	}
	assertMetric(t, h, `auspex_geoip_lookups_total{database="city",result="found"}`, 1)
	assertMetric(t, h, `auspex_geoip_lookups_total{database="asn",result="found"}`, 1)
}

func TestUnknownAndNonPublicClientAddressesKeepTypeDefaults(t *testing.T) {
	t.Parallel()
	h := harness.New(t, withGeoIP(cityTestDB, asnTestDB))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	for _, ip := range []string{
		"9.9.9.9",         // public, absent from the test MMDBs
		"10.1.2.3",        // RFC 1918
		"172.16.5.4",      // RFC 1918
		"192.168.1.1",     // RFC 1918
		"100.64.0.1",      // CGNAT
		"127.0.0.1",       // loopback
		"169.254.1.1",     // link-local
		"::1",             // loopback
		"fe80::1",         // link-local
		"fd00::1",         // ULA
		"::ffff:10.0.0.1", // IPv4-mapped RFC 1918
	} {
		t.Run(ip, func(t *testing.T) {
			sendFromClient(t, stream, ip)
			awaitRowFrom(t, h, ip)
			if got := queryGeo(t, h, ip); got != (geo{}) {
				t.Errorf("geo = %+v, want type defaults", got)
			}
		})
	}
	for _, db := range []string{"city", "asn"} {
		assertMetric(t, h, `auspex_geoip_lookups_total{database="`+db+`",result="not_found"}`, 1)
		assertMetric(t, h, `auspex_geoip_lookups_total{database="`+db+`",result="not_public"}`, 10)
	}
}

func TestUndecodableRecordCountsAsErrorAndKeepsTypeDefaults(t *testing.T) {
	t.Parallel()
	const clientIP = "89.160.20.130"
	h := harness.New(t, withGeoIP(cityTestDB, ""), harness.WithConfig(func(cfg *config.Config, _ string) {
		if err := os.WriteFile(cfg.GeoIP.ASNDatabase, corruptRecord(t, asnTestDB, clientIP), 0o600); err != nil {
			t.Fatal(err)
		}
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})

	sendFromClient(t, stream, clientIP)

	awaitRowFrom(t, h, clientIP)
	got := queryGeo(t, h, clientIP)
	if got.asn != 0 || got.asOrg != "" {
		t.Errorf("asn, as_org = %d, %q, want type defaults", got.asn, got.asOrg)
	}
	assertMetric(t, h, `auspex_geoip_lookups_total{database="asn",result="error"}`, 1)
	assertMetric(t, h, `auspex_geoip_lookups_total{database="city",result="found"}`, 1)
}

// corruptRecord returns the named test MMDB with the data record of ip
// turned from a map into a uint16, so it is found but can't be decoded.
func corruptRecord(t *testing.T, name, ip string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "geoip", name))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := maxminddb.OpenBytes(bytes.Clone(data))
	if err != nil {
		t.Fatal(err)
	}
	res := reader.Lookup(netip.MustParseAddr(ip))
	if !res.Found() {
		t.Fatalf("%s is not in %s", ip, name)
	}
	const dataSectionSeparator = 16
	searchTree := reader.Metadata.NodeCount * reader.Metadata.RecordSize / 4
	const uint16Control = 0b101 << 5
	data[int(searchTree)+dataSectionSeparator+int(res.Offset())] = uint16Control
	return data
}

func TestMissingMMDBsArePickedUpWithoutRestart(t *testing.T) {
	t.Parallel()
	h := harness.New(t, withGeoIP("", ""))

	if code, _ := h.AdminGet(t, "/readyz"); code != 200 {
		t.Errorf("GET /readyz = %d, want 200 without MMDBs", code)
	}
	for _, db := range []string{"city", "asn"} {
		assertMetric(t, h, `auspex_geoip_database_loaded{database="`+db+`"}`, 0)
	}
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	sendFromClient(t, stream, "89.160.20.130")
	awaitRowFrom(t, h, "89.160.20.130")
	if got := queryGeo(t, h, "89.160.20.130"); got != (geo{}) {
		t.Errorf("geo before MMDBs appear = %+v, want type defaults", got)
	}

	installMMDB(t, h.Config.GeoIP.CityDatabase, cityTestDB)
	installMMDB(t, h.Config.GeoIP.ASNDatabase, asnTestDB)
	awaitMetric(t, h, `auspex_geoip_database_loaded{database="city"}`, 1)
	awaitMetric(t, h, `auspex_geoip_database_loaded{database="asn"}`, 1)

	sendFromClient(t, stream, "89.160.20.131")
	awaitRowFrom(t, h, "89.160.20.131")
	if got := queryGeo(t, h, "89.160.20.131"); got != linkoping {
		t.Errorf("geo after MMDBs appear = %+v, want %+v", got, linkoping)
	}
	assertMetric(t, h, `auspex_geoip_reloads_total{database="city",result="success"}`, 1)
	assertMetric(t, h, `auspex_geoip_reloads_total{database="city",result="failure"}`, 0)
	assertMetric(t, h, `auspex_geoip_database_build_timestamp_seconds{database="city"}`, testDBBuildEpoch)
	assertMetric(t, h, `auspex_geoip_database_build_timestamp_seconds{database="asn"}`, testDBBuildEpoch)
}

func TestReplacedMMDBSwitchesLookupsAndCorruptOneIsRejected(t *testing.T) {
	t.Parallel()
	h := harness.New(t, withGeoIP(cityTestDB, asnTestDB))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	assertMetric(t, h, `auspex_geoip_reloads_total{database="city",result="success"}`, 1)

	installMMDB(t, h.Config.GeoIP.CityDatabase, countryTestDB)
	awaitMetric(t, h, `auspex_geoip_reloads_total{database="city",result="success"}`, 2)

	countryOnly := linkoping
	countryOnly.subdivision, countryOnly.city = "", ""
	countryOnly.latitude, countryOnly.longitude, countryOnly.accuracyRadius = 0, 0, 0
	sendFromClient(t, stream, "89.160.20.140")
	awaitRowFrom(t, h, "89.160.20.140")
	if got := queryGeo(t, h, "89.160.20.140"); got != countryOnly {
		t.Errorf("geo after replacement = %+v, want %+v", got, countryOnly)
	}

	writeFileAtomic(t, h.Config.GeoIP.CityDatabase, []byte("not an mmdb"))
	awaitMetric(t, h, `auspex_geoip_reloads_total{database="city",result="failure"}`, 1)

	sendFromClient(t, stream, "89.160.20.141")
	awaitRowFrom(t, h, "89.160.20.141")
	if got := queryGeo(t, h, "89.160.20.141"); got != countryOnly {
		t.Errorf("geo after corrupt replacement = %+v, want the last good data %+v", got, countryOnly)
	}
	assertMetric(t, h, `auspex_geoip_database_loaded{database="city"}`, 1)
	assertMetric(t, h, `auspex_geoip_reloads_total{database="city",result="success"}`, 2)
}

// metric returns the value of one series from /metrics, failing if absent.
func metric(t *testing.T, h *harness.Harness, series string) float64 {
	t.Helper()
	v, ok := scrape(t, h, series)
	if !ok {
		t.Fatalf("/metrics lacks %s", series)
	}
	return v
}

func scrape(t *testing.T, h *harness.Harness, series string) (float64, bool) {
	t.Helper()
	_, body := h.AdminGet(t, "/metrics")
	for line := range strings.Lines(body) {
		value, found := strings.CutPrefix(strings.TrimSpace(line), series+" ")
		if !found {
			continue
		}
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			t.Fatalf("parse %s: %v", line, err)
		}
		return v, true
	}
	return 0, false
}

func assertMetric(t *testing.T, h *harness.Harness, series string, want float64) {
	t.Helper()
	if got := metric(t, h, series); got != want {
		t.Errorf("%s = %v, want %v", series, got, want)
	}
}

// awaitMetric advances the clock until the series reaches want, so the
// MMDB poll runs.
func awaitMetric(t *testing.T, h *harness.Harness, series string, want float64) {
	t.Helper()
	h.Await(t, func() (bool, string) {
		got, _ := scrape(t, h, series)
		return got == want, fmt.Sprintf("%s = %v, want %v", series, got, want)
	})
}
